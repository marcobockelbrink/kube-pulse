# Datenschutz / Privacy

## App-Datenschutz in App Store Connect („Daten, die erfasst werden“)

**Antwort: „Wir erfassen keine Daten von dieser App.“ / "Data Not Collected"**

Begründung (Apples Definition: „erfasst“ = vom Entwickler oder Drittanbietern
außerhalb des Geräts gespeichert/abrufbar):
- Keine eigenen Server des Entwicklers, keine Analyse-, Werbe- oder
  Absturz-SDKs, kein Tracking.
- Die App spricht nur mit Diensten, die der Nutzer selbst einrichtet:
  seinem kube-pulse-Agenten im Kubernetes-Cluster und seinem Anmeldedienst (OIDC).
- Auf dem Gerät gespeichert: Cluster-Liste, Verlauf (7 Tage), Tokens und
  Zertifikate im Schlüsselbund, Geräteschlüssel in der Secure Enclave. Nichts
  davon geht an den Entwickler; Cluster-Liste und Verlauf sind vom Backup
  ausgenommen.
- Absturzberichte nur, falls der Nutzer sie in iOS für Entwickler freigibt
  (Apple-Standard, nicht Teil der App).

### Ab der Version mit Push (vor dem Einreichen von Hand ändern)

Mit Push speichert der Relay des Entwicklers (Standard-Push-Server) je Anmeldung eine
zufällige Geräte-ID und das APNs-Geräte-Token. Vorschlag für App Store Connect:
„Kennungen → Geräte-ID“, Zweck „App-Funktionalität“, **nicht** mit der Identität verknüpft,
kein Tracking. Alles andere bleibt „nicht erfasst“ (Clusternamen und Details erreichen den
Relay nie im Klartext). App-Datenschutz lässt sich nur in der Weboberfläche ändern.
Volltext: Webseite, Abschnitt `#push-ios`.

Ab der Version mit „Nicht erreichbar“ und Schlafzeiten (0.8.0 des Relays) speichert der Relay
zusätzlich je Cluster-ID die Zeit der letzten Meldung und der Abmeldung des Agenten sowie die
in der App gesetzten Schlafzeiten (Zeitzone, Wochenfenster). Das sind keine Daten über die
Person oder das Gerät; an den Angaben in App Store Connect ändert sich nichts.

Ab der Version mit Widgets fragen diese den Relay auch bei geschlossener App nach dem Status (nur Cluster mit einem
Schalter an, gleiche zufällige Kennungen). Gespeichert wird dabei nichts Neues; an den Angaben ändert sich nichts.

## Datenschutzerklärung (Text für die Datenschutz-URL)

### Deutsch
Kube Pulse ist eine rein lesende Überwachungs-App für Kubernetes. Die App
erhebt keine personenbezogenen Daten für den Entwickler und gibt keine Daten an
Dritte weiter. Es gibt keine Werbung, kein Tracking und keine Analyse.

Die App verbindet sich ausschließlich mit Diensten, die du selbst einrichtest:
deinem kube-pulse-Agenten im Cluster und deinem Anmeldedienst (OpenID Connect).
Was diese Dienste speichern, bestimmt ihr Betreiber.

Auf deinem iPhone speichert die App: die Liste deiner Cluster, den Verlauf der
letzten 7 Tage, Anmelde-Tokens und Gerätezertifikate (im iOS-Schlüsselbund) und
einen Geräteschlüssel (in der Secure Enclave, nicht exportierbar). Diese Daten
verlassen dein Gerät nur in Richtung deines eigenen Clusters bzw. Anmeldedienstes.
Entfernst du einen Cluster, löscht die App seine Daten sofort. Löschst du die
App, entfernt iOS Cluster-Liste und Verlauf; Einträge im Schlüsselbund kann iOS
behalten – die App löscht sie beim ersten Start nach einer Neuinstallation, bevor
sie irgendetwas anderes tut.

Kontakt: über GitHub, github.com/marcobockelbrink/kube-pulse (Issues).

### English
Kube Pulse is a read-only monitoring app for Kubernetes. The app does not
collect personal data for the developer and does not share data with third
parties. There are no ads, no tracking and no analytics.

The app only connects to services you set up yourself: your kube-pulse agent in
your cluster and your identity provider (OpenID Connect). What those services
store is up to their operator.

On your iPhone the app stores: your cluster list, the history of the last 7
days, sign-in tokens and device certificates (in the iOS keychain) and a device
key (in the Secure Enclave, not exportable). This data only leaves your device
towards your own cluster or identity provider. When you remove a cluster, the
app deletes its data immediately. When you delete the app, iOS removes the
cluster list and history; keychain items may be kept by iOS – the app wipes them
on its first launch after a reinstall, before doing anything else.

Contact: via GitHub, github.com/marcobockelbrink/kube-pulse (issues).
