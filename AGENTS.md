# iOS releases and hardware checks

- Release ntcamera as a Go module. Apple signing belongs to the team publishing the containing app. Treat a TestFlight run as optional app integration coverage when assessing a module release.
- When updating iOS support claims, record the tested revision, device, signing method, and observed behavior in the [iOS guide](docs/hugo/content/guide/ios.md). Distinguish an explicit pause and resume from a UIKit background and foreground transition.
- Keep the [README](README.md) and the [guide’s validation limits](docs/hugo/content/guide/limits.md) consistent with those results.
