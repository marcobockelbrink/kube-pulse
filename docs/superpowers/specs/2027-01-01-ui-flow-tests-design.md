# UI flow tests on iPhone and Android

Approved by Marco on 2027-01-01.

**Why.** The rotation bug fixed in 1.6.2 reached the testers. Android had no test that operates the real app on a
device, and the iPhone tour never rotated. Both apps shall cover the same flows.

**Flows** (names in `testdata/uiflows/flows.txt`, the same in both apps):

| Flow | What must hold |
|------|----------------|
| `overviewShowsDemoClusters` | the overview lists the three demo clusters |
| `tourThroughScreens` | cluster page, history, settings and cluster settings open |
| `renameAndRestoreOriginalName` | a new name shows in settings and overview; the original name comes back |
| `rotationKeepsThePage` | the open cluster page stays after rotating there and back |
| `endingTheDemoOnAClusterPageShowsTheStart` | the app lands on the start page |
| `longHistoryTitlesWrap` | a long event title on a cluster's history is not cut off |
| `textsFollowTheLanguage` | German and English texts |

**Approaches.** Chosen: the native tools of each platform (XCUITest; Compose UI test on a Gradle managed device).
Rejected: one shared tool such as Maestro (one script, but the iPhone tests would have to be rewritten), and more
Robolectric tests (fast, but not the real app on a device).

**Constraints.** Invented data, no accounts, no real clusters. Nothing in the published apps changes. Android renames a
cluster that the test puts into the app's own encrypted store, because the demo does not allow renaming; the iPhone
preview (`-KPDemo mixed`) already allows it. `scripts/check-ui-flows.sh` fails when one app lacks a flow.

**Not covered.** Watches, widgets, sign-in, real clusters.
