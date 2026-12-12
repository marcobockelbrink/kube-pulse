# ADR-005: Anmeldung per Einladung (ohne OIDC-Anbieter)

Status: accepted · Datum: 2026-12-11 · Entscheider: Marco

## Kontext

Bisher braucht jede Person, die einen Cluster in der App sehen will, einen OIDC-Anbieter (Keycloak, Zitadel) mit eingerichtetem Client ([ADR-003](003-device-enrollment.md)). Wer kube-pulse für die eigenen Cluster ausprobiert, hat meist nur eine kubeconfig. Die Einrichtung des Anbieters ist die Hürde.

Ziel: Wer eine kubeconfig hat, lädt Personen per Link oder QR-Code ein. Jede Person bekommt einen eigenen Namen und eigene Rechte (Kubernetes-RBAC), und der Zugang lässt sich je Person und je Gerät entziehen. OIDC bleibt unverändert und läuft im selben Cluster daneben.

## Entscheidung

- **Die Einladung ist ein Objekt im Cluster.** Eigene CRD `invitations.kubepulse.io` (namespaced, im Namespace des Agenten, Version `v1alpha1`). Im Objekt steht nur der SHA-256 des Codes; der Code (256 Bit Zufall) steht im Link und nirgends sonst. Die CLI `kubepulse invite` legt Einladung und (ohne `--no-binding`) die ClusterRoleBinding für den Nutzer `invite:<person>` an. Die Einladung gilt genau einmal, standardmäßig 15 Minuten, höchstens 24 Stunden.
- **Der Agent bekommt genau ein enges Schreibrecht:** `update` auf `invitations/status`, im eigenen Namespace, sonst nur `get`/`list`/`watch` auf `invitations`. Er darf Einladungen weder anlegen noch löschen noch patchen. Das ist eine **bewusste, begrenzte Ausnahme** von [ADR-001](001-project-context.md) („der Agent liest nur, nichts muss genau einmal geschehen“). Gründe: Die Einmaligkeit hält auch bei zwei Replikas, weil Kubernetes von zwei gleichzeitigen Status-Änderungen mit derselben `resourceVersion` nur eine annimmt (kein `Patch`, kein neuer Versuch bei Konflikt). Und die eingelöste Einladung bleibt als Eintrag für genau dieses Gerät stehen.
- **Zertifikat und Eintrag statt Token.** Beim Einlösen (`RedeemInvitation` am Anmelde-Port, ohne Client-Zertifikat) prüft der Agent Rate-Grenze, Einladung, Ablauf, Code (zeitkonstant) und RBAC für `invite:<person>`. Er signiert das Zertifikat, schreibt zuerst den Status (Fingerabdruck, Geräte-Kennung) und gibt das Zertifikat erst danach heraus. Das Zertifikat (30 Tage) trägt die URI `kubepulse-invite://invite/<person>/<geräte-kennung>`; die Enrollment-CA muss dafür den URI-Host `invite` erlauben (`hack/issue-enrollment-ca.sh`), und `invite` ist als OIDC-Issuer-Name gesperrt. Aufrufe eingeladener Geräte kommen **ohne Token**. Je Aufruf prüft der Agent: Zertifikat gültig, Eintrag des Geräts vorhanden und eingelöst (aus dem lokalen Watch, kein API-Aufruf), Eintrag nennt genau dieses Zertifikat, RBAC für `invite:<person>` (60-Sekunden-Cache). Ein Aufruf mit Einladungs-Zertifikat **und** Token wird abgelehnt.
- **Verlängern in zwei Schritten.** `RenewDevice` (mTLS-Port) stellt mit weniger als 20 Tagen Restlaufzeit ein neues Zertifikat aus, nur mit neuem Schlüssel, höchstens einmal je 10 Minuten und Gerät und Replika. Der Agent trägt es als „ausstehend“ ein. Beim ersten Aufruf damit wird es das gültige, und das alte gilt nicht mehr. Geht die Antwort verloren, bleibt das alte gültig; niemand wird ausgesperrt.
- **Entziehen durch Löschen des Eintrags.** `kubepulse invite revoke <person> [--device ID | --id EINLADUNG]` löscht Einträge (und die Bindung, wenn die CLI sie angelegt hat). Der Agent beendet die offenen Streams des Geräts, sobald sein Watch das Löschen sieht, und lehnt jeden weiteren Aufruf ab.
- **Sperre einzelner Zertifikate für jedes Gerät.** `kubepulse device revoke <seriennummer>` legt ein Objekt `revocations.kubepulse.io` an (läuft mit dem Zertifikat ab). Der Agent liest es nur. Das gilt auch für OIDC-Geräte; CRD und Leserecht gehören immer zum Chart, unabhängig von `invite.enabled`.
- **Agent ohne OIDC.** Mit `--invites` (Chart: `invite.enabled`) darf die Issuer-Liste leer sein. Der Agent startet nur, wenn seine Enrollment-CA den Host `invite` erlaubt.

## Verworfen

- **ServiceAccount-Token im QR-Code (B):** echter Cluster-Zugang im QR-Code.
- **Agent als eigener Token-Aussteller (C):** zu viel Angriffsfläche.
- **Agent rein lesend, die CLI bindet das Gerät per Bestätigungscode:** Einladen aus der Ferne würde umständlich.
- **Secrets oder ConfigMaps statt CRD:** Das Schreibrecht ließe sich nicht auf Einladungen begrenzen, es gälte für alle Objekte dieser Art im Namespace.
- **Der Agent darf Einladungen löschen** (erste Absprache): Dann verschwände der Eintrag nach dem Einlösen, und weder „wann eingelöst“ noch das Sperren eines einzelnen Geräts nach einer Verlängerung wären möglich. `update` auf den Status ist gleich eng und leistet beides.

## Folgen und Risiken

- **Der QR-Code ist bis zum Einlösen ein Schlüssel.** Wer den Link vor der Person einlöst, ist diese Person; die echte Person scheitert („ungültig oder schon benutzt“). Gegenmittel: kurze Gültigkeit, einmalig, `kubepulse invite list` zeigt die Einlösung, der Betreiber entzieht. Den Link nur über einen Weg schicken, dem man traut.
- **Wer Einladungen anlegen darf, vergibt Identitäten.** Für einen Namen, der schon eine Bindung hat, genügt `create` auf `invitations` im Namespace des Agenten. Das Recht sparsam vergeben.
- **`update` auf `invitations/status` ist gleichbedeutend mit Zugang gewähren.** Wer es hat, kann den Fingerabdruck eines selbst gebauten Zertifikats eintragen (sofern es von der Enrollment-CA signiert ist) oder eine Einladung als eingelöst markieren. Der Chart gibt es nur dem Agenten. Admins und andere Dienste bekommen es nicht.
- **Ein kompromittierter Agent** kann Einladungen als eingelöst markieren (stört) und Zertifikate ausstellen. Das konnte er schon vorher: Er hält die Enrollment-CA. Neu ist: Ein von ihm ausgestelltes Zertifikat braucht keinen Token mehr, wenn er dessen Fingerabdruck in den Status eines bestehenden Einladungs-Objekts schreibt. Anlegen kann er Einladungen weiterhin nicht, also auch keine neuen Namen erfinden, und RBAC für `invite:<person>` entscheidet über die Rechte (eine Person ohne Bindung sieht nichts).
- **Erste CRDs im Chart.** Helm installiert CRDs nur bei der Erstinstallation und aktualisiert sie nie. Vor `helm upgrade` die beiden Dateien aus `crds/` von Hand anwenden ([deploy.md](../deploy.md#crds-bei-installation-und-upgrade)). Fehlt die Revocation-CRD, prüft der Agent keine Sperren (Warnung im Log); fehlt die Invitation-CRD, sind Einladungen „nicht verfügbar“.
- **Uhren.** Der Signierer setzt `NotBefore` eine Minute zurück. Geht die Uhr einer Replika mehr als eine Minute nach, lehnt sie ein frisches Zertifikat als noch nicht gültig ab. NTP auf den Knoten.
- **Zwei Replikas.** Jede Replika hat ihren eigenen Watch. Für einen Moment nach dem Einlösen oder Verlängern kann die andere Replika den Eintrag noch nicht sehen und antwortet „nicht verfügbar“; die App zeigt „nicht erreichbar“ und versucht es erneut.
- **Entzug wirkt sofort auf der Replika mit aktuellem Watch,** auf einer von der API getrennten Replika spätestens nach 5 Minuten (danach antwortet sie „nicht verfügbar“, nie „Zugriff“).
- **Nicht geschützt:** Es gibt keine zweite Stufe (kein MFA) bei der Einladung. Ein Gerät, das länger als 30 Tage nicht geöffnet wird, braucht eine neue Einladung (verlängert wird nur, solange die App offen ist). Ein kopierter Geräteschlüssel (der Schlüssel liegt in Secure Enclave bzw. Keystore und ist nicht exportierbar) ließe sich zum Verlängern nutzen; das echte Gerät verliert dann den Zugang und der Vorfall fällt im Audit-Log auf. `device revoke` sperrt ein Zertifikat, nicht eine Person. Eingeladene Personen haben keine Gruppen; Rechte hängen am Namen. Wer Admin im Cluster ist, kann alles davon umgehen; das liegt außerhalb dieses Modells.

## Ergänzung: Härtungen im selben Release

`at_hash` des ID-Tokens beim OIDC-Enrollment wird geprüft, mehrere `authorization`-Header am Anmelde-Port werden mit eigenem Audit-Grund abgelehnt, die Android-App verbietet Klartext ausdrücklich (Network Security Config; der Vertrauensweg über die Server-CA aus dem Link bleibt unberührt). Einzelheiten: [security-grpc.md](../security-grpc.md).

## English

Clusters without an OIDC provider can be joined by invitation. `kubepulse invite <person>` creates an `Invitation` custom resource (only the SHA-256 of a 256-bit code is stored) and, unless `--no-binding`, a ClusterRoleBinding for the user `invite:<person>`; the one-time link or QR code is valid 15 minutes by default, 24 hours at most.

The agent gets exactly one narrow write right, `update` on `invitations/status` in its own namespace (plus read on `invitations`; no create, delete or patch). This is a deliberate, bounded exception to ADR-001 ("the agent only reads"): the update with the read `resourceVersion` makes redemption happen exactly once even with two replicas, and the redeemed entry stays as the record of that one device. The device gets a certificate (`kubepulse-invite://invite/<person>/<device id>`, 30 days) instead of a token; on every call the agent checks the certificate against the live entry and RBAC for `invite:<person>`. Renewal is two-step (a new key, a pending certificate that becomes current on first use). Deleting the entry revokes a device at once; `kubepulse device revoke <serial>` blocks a single certificate of any device.

Consequences: the link is a key until redeemed; whoever may create invitations or write their status grants identities and access; the chart gives the status right only to the agent; Helm does not install or update CRDs on upgrade, so apply the two CRD files before upgrading; replica clocks must be in sync (NTP); a just-redeemed or just-renewed device may see "unreachable" for a moment. Not protected: there is no second factor on redemption, a copied device key can renew until noticed, `device revoke` blocks one certificate and not a person. Rejected: a service account token in the QR code, the agent as its own token issuer, a read-only agent with a confirmation code, secrets or config maps instead of a CRD (the write right could not be narrowed), and letting the agent delete invitations (no record of the device would remain).
