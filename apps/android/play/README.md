# Google Play: store listing and review

**English** · [Deutsch](README.de.md)

Source of truth for the Play Store listing of Kube Pulse (`io.github.marcobockelbrink.kubepulse`).
Uploads go through the Play Developer API, never automatically from CI; credentials stay outside the repo.

| Path | Content | Play Console |
| --- | --- | --- |
| `de-DE/`, `en-US/` | `title.txt` (≤ 30 characters), `short_description.txt` (≤ 80), `full_description.txt` (≤ 4000) | Store listing |
| `graphics/icon-512.png` | App icon 512 × 512 | Store listing → Graphics |
| `graphics/feature-1024x500.png` | Feature graphic 1024 × 500 | Store listing → Graphics |
| `screenshots/de-DE/`, `screenshots/en-US/` | Phone screenshots 1080 × 1920 per language, demo mode, light; capture with `screenshots/capture.sh` (running emulator, debug APK; launch extras `kp.demo`/`kp.screen`); `07-widgets.png` is built by `apps/ios/AppStore/screenshots/widgets.sh` | Store listing → Phone |
| `screenshots/wear/de-DE/`, `screenshots/wear/en-US/` | Pictures of the watch app (Wear OS) per language: 454 × 454, square, no frame, no transparency; see [Watch pictures](#watch-pictures-wear-os) | Store listing → Wear OS |
| `data_safety.md` | "Data safety" answers (matching the privacy page), with a section on the watch app | Policy → Data safety |
| `review_notes.txt` | Notes for Google's review: demo mode ("Try the demo"), watch app and watch face, permissions | App access → Instructions |

- Privacy policy URL: `https://kube-pulse.app/datenschutz/` (en: `/en/privacy/`).
- App access: "All or some functionality is restricted" – reviewers have no cluster;
  the demo needs no account, for instructions see `review_notes.txt`.
- Screenshots come from the demo mode in the emulator (no real cluster data).
- Change the texts here and then upload them, not the other way round.
- The watch app (Wear OS) is in closed testing, not public yet. The long description already names it because Google rejects a Wear track
  otherwise; the listing is visible to testers only while the app is not in production. Website and advertising texts will name
  Wear OS only after the test on a real watch.

## Watch pictures (Wear OS)

Three pictures per language: `01-cluster.png` (list), `02-staging.png` (a cluster's page with faults), `03-zifferblatt.png` (watch face
with our complication); 454 × 454, square, no frame, no transparency. They show the real watch app in the emulator with made-up data: the
demo names (`core/demo/DemoScenario.kt`: Production (German "Produktion") red, Staging yellow, docker-lab green) and fault texts in the phone app's wording,
rebuilt by hand.

The emulator has no paired phone, so the packets come through a throwaway receiver that is never committed:

1. Start the emulator without saving anything (AVD with Wear OS 6, 454 × 454, not round):
   `emulator -avd <AVD> -read-only -no-window -no-snapshot-save -port <free port>`
2. In the working tree only, create `apps/android/wear/src/debug/`: an `AndroidManifest.xml` with a `BroadcastReceiver` and its class. The
   receiver reads `files/shot.json` and calls the real `deliver(listOf(json), app.model, app.face, app.faceLoader::refresh)` from `PhoneLink.kt` with it, exactly as
   `PhoneListener` does. Then `./gradlew :wear:assembleDebug` and install the debug APK.
3. Language and time format: `adb shell cmd locale set-app-locales io.github.marcobockelbrink.kubepulse --locales de-DE` (or `en-US`) and
   `adb shell settings put system time_12_24 24` (or `12`). The language of the watch itself cannot be changed without a phone.
4. Build a packet (`WatchPayload`, version 1: `epoch`, `seq`, `demo`, `clusters` with `id`, `name`, `light`, `at`, `faults`, `moreFaults`,
   `faultsAt`; no `relay`), push it to `/data/local/tmp`, copy it to `files/shot.json` with `run-as` and trigger the receiver with
   `adb shell am broadcast`.
5. Capture list and cluster page with `demo: true` (badge "Demo"): start the app, send the packet, `adb exec-out screencap -p`, then tap
   "Staging" (`adb shell input tap`).
6. Watch face: it never shows demo examples. So send the same packet with `demo: false` (made-up names, no relay). Before that, choose the
   preinstalled watch face "Utility", set the middle slot to "Kube Pulse" and the date slot to "Empty" (otherwise it shows English text).
   The watch face draws our symbol in one colour, its own.
7. `adb emu kill`, delete `apps/android/wear/src/debug/`, check `git status`. The captures have an alpha channel: convert them to RGB
   before committing (Google accepts no transparency).

Check and upload (scripts outside the repository): `play_wear_listing.py <repo> check` compares pictures and long description with the
listing and changes nothing, `upload` replaces only the Wear pictures and the long description. The watch bundle is uploaded by
`playup_wear.py <aab> <code> <name> <wear:track>` into exactly one Wear track.
