# Privacy

**English** · [Deutsch](privacy.de.md)

## App Privacy in App Store Connect

Can only be changed in the web interface, not through the API.

**What the app sends to the developer** (only if the user turns on notifications or sends feedback;
no tracking):

| Apple's category | What | When | Purpose | Linked to identity |
|---|---|---|---|---|
| Identifiers → Device ID | random device ID, APNs token | notifications on | App Functionality | no (random IDs only) |
| Contact Info → Email Address | voluntary | feedback | customer support (App Functionality) | yes |
| User Content → Photos, Other User Content | text, up to 3 pictures | feedback | customer support (App Functionality) | yes |

**Why feedback counts as linked:** the server stores text and pictures together with the email address, if one is given,
and that address leads to a person. App Store Connect has one answer per data type, so the stricter one applies to all feedback.

**Why feedback is declared at all:** Apple makes optional feedback forms exempt only if every condition is met, among them
that the form prominently shows the user's name or account name. The app has no accounts, so we do not rely on the exemption
([Apple's rules](https://developer.apple.com/app-store/app-privacy-details/), read on 2026-12-26).

**State in the App Store on 2026-12-23** (public page, version 1.3.1): "Identifiers: Device ID", not linked, purpose
"Other Purposes". **Open:** the feedback details are missing there, and the purpose of the device ID should
be "App Functionality".

No analytics, advertising or crash SDKs. For monitoring, the app talks only to the user's agent and
identity provider. Cluster list, history (7 days), tokens, certificates and device keys stay on the device.
Crash reports exist only if the user shares them with developers in iOS (Apple default, not part of the app).

### What the relay stores for notifications

Per registration: device ID, APNs token, switches and thresholds, and the last reported and delivered status. Per random
cluster ID: open notices (severity and encrypted short text) and the cluster's encrypted settings.
Cluster names and details never reach it in plain text. Full text: website, section `#push-ios`.

From the version with "Unreachable" and sleep times (relay 0.8.0), the relay additionally
stores, per cluster ID, the time of the agent's last report and sign-off and the
sleep times set in the app (time zone, weekly windows). This is no data about the
person or the device; the details in App Store Connect do not change.

From the version with widgets, these ask the relay for the status even when the app is closed (only clusters with a
switch on, same random IDs). Nothing new is stored in the process; the details do not change.

From version 1.6 with the Apple Watch app, the watch also asks the relay for the status: the same
request and the same random IDs as for the widgets, signed with a derived read key that can only read this
status. The relay stores nothing new for this. Cluster names, last colour, short fault texts and the read key are in the watch's
keychain, a copy of what was last sent is in the iPhone's keychain; none of it goes to the developer. The details do not change.

Newer agents also tell the relay that a platform update is running (not which one). This is no data about the person or
the device. Full text: website, section `#apple-watch`.

## Privacy policy

The website is authoritative: <https://kube-pulse.app/en/privacy/> (source: `site/public/en/privacy/index.html`).
There is deliberately no second version here.
