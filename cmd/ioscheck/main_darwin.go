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
	var c checks
	flag.BoolVar(&c.appSwitch, "app-switch", false, "also verify a manual background and foreground transition")
	flag.BoolVar(&c.rotation, "rotation", false, "also check upright and mirrored frames held in portrait and both landscapes, and through rotation")
	flag.BoolVar(&c.multitask, "multitask", false, "also log what Split View, Slide Over or Stage Manager does to capture on an iPad")
	flag.StringVar(&c.expect, "expect-permission", "", `check that the app's camera permission is "not asked", "granted", "denied" or "restricted" and what it does; only "granted" also captures`)
	flag.BoolVar(&c.ask, "ask", false, `with -expect-permission "not asked", show the prompt and give up after 30 s (3 s in the Simulator)`)
	simulator := flag.Bool("simulator", false, "run the checks without a camera in a new iOS Simulator, then delete it; needs no device or signing")
	simType := flag.String("simulator-type", "com.apple.CoreSimulator.SimDeviceType.iPad-Pro-13-inch-M5-12GB", "device type for -simulator")
	simRuntime := flag.String("simulator-runtime", "", "iOS runtime identifier for -simulator; empty for the newest")
	flag.Parse()
	if flag.NArg() != 0 || !c.valid() || *simulator == (*device != "" || *profile != "") || (!*simulator && (*device == "" || *profile == "")) {
		flag.Usage()
		os.Exit(2)
	}
	var err error
	if *simulator {
		err = runSimulator(*bundle, *simType, *simRuntime)
	} else {
		err = run(*device, *profile, *identity, *bundle, c)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// checks are the optional parts of a device run.
type checks struct {
	appSwitch, rotation, multitask, ask bool
	expect                              string
}

func (c checks) valid() bool {
	switch c.expect {
	case "", "not asked", "granted", "denied", "restricted":
		return !c.ask || c.expect == "not asked"
	}
	return false
}

// env selects the checks in Camera Check and says how long they may take.
func (c checks) env() (map[string]string, time.Duration) {
	env := map[string]string{}
	timeout := 165 * time.Second
	if c.expect == "" || c.expect == "granted" {
		env["NTCAMERA_TEST_CAMERA"] = "1"
	}
	if c.expect != "" {
		env["NTCAMERA_EXPECT_PERMISSION"] = c.expect
	}
	if c.ask {
		env["NTCAMERA_CHECK_ASK"] = "1"
	}
	if c.appSwitch {
		env["NTCAMERA_CHECK_SWITCH"] = "1"
		timeout += 5 * time.Minute
	}
	if c.rotation {
		env["NTCAMERA_CHECK_ROTATE"] = "1"
		timeout += 13 * time.Minute
	}
	if c.multitask {
		env["NTCAMERA_CHECK_MULTITASK"] = "1"
		timeout += 7 * time.Minute
	}
	return env, timeout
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

// buildCheck links the package tests and the UIKit host into the bundle.
func buildCheck(app, sdk string) error {
	build := command("sh", "scripts/ios-go.sh", "test", "-c", "-tags", "ntcamera_avfoundation ntcamera_devicecheck", "-o", filepath.Join(app, "CameraCheck"), ".")
	build.Env = append(os.Environ(), "IOS_SDK="+sdk)
	return stream(build)
}

func run(device, profile, identity, bundle string, c checks) error {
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
	if err := buildCheck(app, "iphoneos"); err != nil {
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
	env, timeout := c.env()
	env["NTCAMERA_CHECK_ID"] = id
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
