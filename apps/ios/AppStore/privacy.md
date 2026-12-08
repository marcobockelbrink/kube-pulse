# Datenschutz / Privacy

## App-Datenschutz in App Store Connect („Daten, die erfasst werden“)

**Antwort: „Wir erfassen keine Daten von dieser App.“ / "Data Not Collected"**

Begründung (Apples Definition: „erfasst“ = vom Entwickler oder Drittanbietern
außerhalb des Geräts gespeichert/abrufbar):
- Keine eigenen Server des Entwicklers, keine Analyse-, Werbe- oder
  Absturz-SDKs, kein Tracking.
- Die App spricht nur mit Diensten, die der Nutzer selbst einrichtet:
  seinem Kubernetes-Agenten (kube-pulse) und seinem Anmeldedienst (OIDC).
- Auf dem Gerät gespeichert: Cluster-Liste, Verlauf (7 Tage), Tokens und
  Zertifikate im Schlüsselbund, Geräteschlüssel in der Secure Enclave. Nichts
  davon geht an den Entwickler; Cluster-Liste und Verlauf sind vom Backup
  ausgenommen.
- Absturzberichte nur, falls der Nutzer sie in iOS für Entwickler freigibt
  (Apple-Standard, nicht Teil der App).

## Datenschutzerklärung (Text für die Datenschutz-URL)

### Deutsch
kube-pulse ist eine rein lesende Überwachungs-App für Kubernetes. Die App
erhebt keine personenbezogenen Daten für den Entwickler und gibt keine Daten an
Dritte weiter. Es gibt keine Werbung, kein Tracking und keine Analyse.

Die App verbindet sich ausschließlich mit Diensten, die du selbst einrichtest:
deinem kube-pulse-Agenten im Cluster und deinem Anmeldedienst (OpenID Connect).
Was diese Dienste speichern, bestimmt ihr Betreiber.

Auf deinem iPhone speichert die App: die Liste deiner Cluster, den Verlauf der
letzten 7 Tage, Anmelde-Tokens und Gerätezertifikate (im iOS-Schlüsselbund) und
einen Geräteschlüssel (in der Secure Enclave, nicht exportierbar). Diese Daten
verlassen dein Gerät nur in Richtung deines eigenen Clusters bzw. Anmeldedienstes.
Beim Löschen der App bzw. eines Clusters werden sie entfernt.

Kontakt: über GitHub, github.com/marcobockelbrink/kube-pulse (Issues).

### English
kube-pulse is a read-only monitoring app for Kubernetes. The app does not
collect personal data for the developer and does not share data with third
parties. There are no ads, no tracking and no analytics.

The app only connects to services you set up yourself: your kube-pulse agent in
your cluster and your identity provider (OpenID Connect). What those services
store is up to their operator.

On your iPhone the app stores: your cluster list, the history of the last 7
days, sign-in tokens and device certificates (in the iOS keychain) and a device
key (in the Secure Enclave, not exportable). This data only leaves your device
towards your own cluster or identity provider. It is removed when you delete
the app or the cluster.

Contact: via GitHub, github.com/marcobockelbrink/kube-pulse (issues).
