//go:build darwin && !ios

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// simulatorRuns are the Simulator launches, one per camera permission. The
// last one leaves the permission prompt up, so it comes last.
var simulatorRuns = []struct {
	privacy, expect string
	env             map[string]string
}{
	{"reset", "not asked", nil},
	{"revoke", "denied", nil},
	{"grant", "granted", nil},
	{"reset", "not asked", map[string]string{"NTCAMERA_CHECK_ASK": "1"}},
}

// runSimulator runs Camera Check in a Simulator it creates and deletes. The
// Simulator has no camera. Its camera permission is set before each launch
// with simctl privacy, so no prompt needs an answer. Nothing is signed with
// an identity: the bundle gets an ad hoc signature.
func runSimulator(bundle, deviceType, runtime string) error {
	work, err := os.MkdirTemp("", "ntcamera-simulator-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	app := filepath.Join(work, "CameraCheck.app")
	if err := os.Mkdir(app, 0700); err != nil {
		return err
	}
	info := filepath.Join(app, "Info.plist")
	if err := os.WriteFile(info, infoPlist, 0600); err != nil {
		return err
	}
	if err := stream(command("plutil", "-replace", "CFBundleIdentifier", "-string", bundle, info)); err != nil {
		return err
	}
	if err := stream(command("plutil", "-replace", "CFBundleSupportedPlatforms", "-json", `["iPhoneSimulator"]`, info)); err != nil {
		return err
	}
	if err := buildCheck(app, "iphonesimulator"); err != nil {
		return err
	}
	if err := stream(command("codesign", "--force", "--sign", "-", app)); err != nil {
		return err
	}
	create := []string{"simctl", "create", "ntcamera-check-" + filepath.Base(work), deviceType}
	if runtime != "" {
		create = append(create, runtime)
	}
	out, err := command("xcrun", create...).Output()
	if err != nil {
		return fmt.Errorf("create a Simulator: %w", err)
	}
	udid := strings.TrimSpace(string(out))
	remove := func() {
		_ = command("xcrun", "simctl", "shutdown", udid).Run()
		_ = command("xcrun", "simctl", "delete", udid).Run()
	}
	defer remove()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)
	go func() {
		if _, ok := <-stop; ok {
			remove()
			os.RemoveAll(work)
			os.Exit(1)
		}
	}()
	fmt.Println("Simulator", udid)
	if err := stream(command("xcrun", "simctl", "boot", udid)); err != nil {
		return err
	}
	if err := stream(command("xcrun", "simctl", "bootstatus", udid, "-b")); err != nil {
		return err
	}
	if err := stream(command("xcrun", "simctl", "install", udid, app)); err != nil {
		return err
	}
	var failed []string
	for i, r := range simulatorRuns {
		_ = exec.Command("xcrun", "simctl", "terminate", udid, bundle).Run()
		args := []string{"simctl", "privacy", udid, r.privacy, "camera"}
		if err := stream(command("xcrun", append(args, bundle)...)); err != nil {
			return err
		}
		id := fmt.Sprintf("%s-%d", filepath.Base(work), i)
		env := map[string]string{"NTCAMERA_CHECK_ID": id, "NTCAMERA_CHECK_SIMULATOR": "1", "NTCAMERA_EXPECT_PERMISSION": r.expect}
		for k, v := range r.env {
			env[k] = v
		}
		launch := command("xcrun", "simctl", "launch", "--terminate-running-process", udid, bundle)
		launch.Env = os.Environ()
		for k, v := range env {
			launch.Env = append(launch.Env, "SIMCTL_CHILD_"+k+"="+v)
		}
		if err := stream(launch); err != nil {
			return err
		}
		fmt.Printf("--- camera permission %s (%s)\n", r.expect, r.privacy)
		result, err := simulatorResult(udid, bundle, id)
		if err != nil {
			return err
		}
		if result != "PASS" {
			failed = append(failed, r.expect)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("Camera Check failed in the Simulator with permission %s", strings.Join(failed, ", "))
	}
	fmt.Println("PASS")
	return nil
}

// simulatorResult waits for a launch's result and prints its log.
func simulatorResult(udid, bundle, id string) (string, error) {
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		out, err := exec.Command("xcrun", "simctl", "get_app_container", udid, bundle, "data").Output()
		if err != nil {
			continue
		}
		docs := filepath.Join(strings.TrimSpace(string(out)), "Documents")
		result, err := os.ReadFile(filepath.Join(docs, "check-"+id+".result"))
		if err != nil {
			continue
		}
		if output, err := os.ReadFile(filepath.Join(docs, "check-"+id+".log")); err == nil {
			fmt.Print(string(output))
		}
		return strings.TrimSpace(string(result)), nil
	}
	return "", errors.New("timed out waiting for Camera Check in the Simulator")
}
