//go:build darwin && !ios

// Command ioscheck builds and runs Camera Check from an ntcamera checkout.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

//go:embed Info.plist
var infoPlist []byte

func main() {
	device := flag.String("device", "", "paired device name or identifier")
	profile := flag.String("profile", "", "development provisioning profile covering the device")
	identity := flag.String("identity", "Apple Development", "signing identity name or certificate SHA-1")
	bundle := flag.String("bundle-id", "dev.nimbleterminal.ntcamera.devicecheck", "test app bundle identifier")
	manual := flag.Bool("app-switch", false, "also verify a manual background and foreground transition")
	flag.Parse()
	if *device == "" || *profile == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*device, *profile, *identity, *bundle, *manual); err != nil {
		log.Fatal(err)
	}
}

func command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	return cmd
}

func stream(cmd *exec.Cmd) error {
	cmd.Stdout = os.Stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", cmd.Args[0], err)
	}
	return nil
}

func prepareBundle(work, app, profile, bundle string) error {
	signed, err := os.ReadFile(profile)
	if err != nil {
		return err
	}
	embedded := filepath.Join(app, "embedded.mobileprovision")
	if err := os.WriteFile(embedded, signed, 0600); err != nil {
		return err
	}
	decoded, err := command("security", "cms", "-D", "-i", embedded).Output()
	if err != nil {
		return fmt.Errorf("decode provisioning profile: %w", err)
	}
	extract := command("plutil", "-extract", "Entitlements", "json", "-o", "-", "--", "-")
	extract.Stdin = bytes.NewReader(decoded)
	data, err := extract.Output()
	if err != nil {
		return fmt.Errorf("read profile entitlements: %w", err)
	}
	var allowed struct {
		ID    string `json:"application-identifier"`
		Team  string `json:"com.apple.developer.team-identifier"`
		Debug bool   `json:"get-task-allow"`
	}
	if err := json.Unmarshal(data, &allowed); err != nil {
		return err
	}
	prefix, _, ok := strings.Cut(allowed.ID, ".")
	id := prefix + "." + bundle
	match, err := path.Match(allowed.ID, id)
	if err != nil || !ok || !match || !allowed.Debug || allowed.Team == "" {
		return fmt.Errorf("profile must allow development signing for %q", bundle)
	}
	entitlements := command("plutil", "-convert", "xml1", "-o", filepath.Join(work, "entitlements.plist"), "--", "-")
	claims := map[string]any{"application-identifier": id, "com.apple.developer.team-identifier": allowed.Team, "get-task-allow": true}
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(claims); err != nil {
		return err
	}
	entitlements.Stdin = &input
	if err := stream(entitlements); err != nil {
		return err
	}
	info := filepath.Join(app, "Info.plist")
	if err := os.WriteFile(info, infoPlist, 0600); err != nil {
		return err
	}
	return stream(command("plutil", "-replace", "CFBundleIdentifier", "-string", bundle, info))
}

func run(device, profile, identity, bundle string, manual bool) error {
	work, err := os.MkdirTemp("", "ntcamera-device-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	app := filepath.Join(work, "CameraCheck.app")
	if err := os.Mkdir(app, 0700); err != nil {
		return err
	}
	if err := prepareBundle(work, app, profile, bundle); err != nil {
		return err
	}
	build := command("sh", "scripts/ios-go.sh", "test", "-c", "-tags", "ntcamera_avfoundation ntcamera_devicecheck", "-o", filepath.Join(app, "CameraCheck"), ".")
	build.Env = append(os.Environ(), "IOS_SDK=iphoneos")
	if err := stream(build); err != nil {
		return err
	}
	if err := stream(command("codesign", "--force", "--sign", identity, "--entitlements", filepath.Join(work, "entitlements.plist"), app)); err != nil {
		return err
	}
	if err := stream(command("xcrun", "devicectl", "device", "install", "app", "--device", device, app)); err != nil {
		return err
	}
	// The host writes a separate result for each launch, including after reinstall.
	id := filepath.Base(work)
	env := map[string]string{"NTCAMERA_CHECK_ID": id, "NTCAMERA_TEST_CAMERA": "1"}
	timeout := 150 * time.Second
	if manual {
		env["NTCAMERA_CHECK_SWITCH"] = "1"
		timeout = 7 * time.Minute
	}
	vars, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if err := stream(command("xcrun", "devicectl", "device", "process", "launch", "--terminate-existing", "--device", device, "--environment-variables", string(vars), bundle)); err != nil {
		return err
	}
	fmt.Println("Keep the device unlocked and follow the instructions in Camera Check.")
	fetch := func(ext string) ([]byte, error) {
		dest := filepath.Join(work, ext)
		cmd := exec.Command("xcrun", "devicectl", "device", "copy", "from", "--timeout", "8", "--device", device, "--domain-type", "appDataContainer", "--domain-identifier", bundle, "--source", "Documents/check-"+id+"."+ext, "--destination", dest)
		if err := cmd.Run(); err != nil {
			return nil, err
		}
		return os.ReadFile(dest)
	}
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		result, err := fetch("result")
		if err != nil {
			continue
		}
		if output, err := fetch("log"); err == nil {
			fmt.Print(string(output))
		} else {
			fmt.Fprintf(os.Stderr, "Could not fetch device test log: %v\n", err)
		}
		if strings.TrimSpace(string(result)) != "PASS" {
			return fmt.Errorf("Camera Check result: %s", strings.TrimSpace(string(result)))
		}
		fmt.Println("PASS")
		return nil
	}
	return errors.New("timed out waiting for the device; check the result in Camera Check")
}
