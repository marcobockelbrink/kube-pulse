# Setup-Link v2: Fingerabdruck der Server-CA statt ganzer CA

Stand: 2026-12-11, mit Marco abgestimmt (Weg 1).

## Warum

Der Setup-Link für GKE-Staging ist 877 Zeichen lang, fast drei Viertel davon ist
die eingebettete Server-CA (477 Byte DER, base64url). Der QR-Code wird dadurch
Version 24 (113×113 Module). Das iPhone liest ihn, der Google Code Scanner der
Android-App am Monitor aus der Hand nicht. Mit dem SHA-256-Fingerabdruck der CA
statt der CA selbst wird der Link ca. 290 Zeichen lang, der QR-Code ca.
Version 10 (57×57).

## Ziele

- Link `v=2` mit `caf=<base64url(SHA-256(CA-DER)), ohne Padding>` (43 Zeichen)
  statt `ca=<DER>`.
- Die App holt die CA beim ersten Kontakt vom Agenten, prüft sie gegen den
  Fingerabdruck und speichert sie. Danach ist alles wie bei v1: die gespeicherte
  CA ist der einzige Vertrauensanker.
- `v=1` bleibt in beiden Apps und in `internal/setuplink` gültig.
- iOS und Android gleich (Funktionsgleichheit).

## Nicht-Ziele

- Keine Änderung an mTLS, Enroll, Login oder Push.
- Kein neuer gRPC-Aufruf, kein neuer Endpunkt.
- Kein Wechsel des Vertrauensmodells nach der Einrichtung (kein Nachladen der CA
  bei späteren Verbindungen, kein TOFU ohne Fingerabdruck).

## Anti-Ziele (wäre ein Fehlschlag, auch wenn es „funktioniert“)

- Die App vertraut einer CA, deren Fingerabdruck sie nicht geprüft hat, oder
  einer CA aus dem System-Store.
- Ein Angreifer im Netz kann beim Abholen eine eigene CA unterschieben, ohne dass
  der Abgleich fehlschlägt.
- Bestehende Cluster oder v1-Links gehen kaputt.

## Ansätze (Marco hat Weg 1 gewählt)

1. **Agent hängt die Server-CA an seine TLS-Kette** (gewählt). Die App nimmt die
   CA aus dem Handshake, vergleicht den Fingerabdruck und prüft das Leaf danach
   normal gegen diese CA. Kein neues Protokoll, die Leaf-Rotation durch
   cert-manager bleibt möglich.
2. Eigener unauthentifizierter Aufruf „gib mir die CA“ am Enroll-Dienst. Mehr Code
   und mehr Angriffsfläche, kein Gewinn gegenüber 1.
3. Leaf bzw. SPKI pinnen statt CA. Jede Zertifikatserneuerung würde alle
   eingerichteten Geräte aussperren. Verworfen.

## Entwurf

### Link-Format v2 (Vertrag: `internal/setuplink` + `testdata/setuplink/cases.json`)

```
kubepulse://add?v=2&name=<pct>&addr=<host:port>&enroll=<host:port>&issuer=<https-URL>&client=<id>&caf=<base64url(SHA-256)>
```

- Gleiche Regeln wie v1 (kanonische Form, Reihenfolge, Escaping, Fehler-Schlüsselwörter).
- `caf`: genau 32 Byte nach dem Dekodieren, unpadded base64url, sonst Fehler
  mit Schlüsselwort `caf`.
- In v2 ist `ca` unbekannt (Fehler `param`), in v1 ist `caf` unbekannt.
- `Link` in Go bekommt `CASHA256 [32]byte` zusätzlich; bei v1 wird er aus der CA
  berechnet, bei v2 ist `ServerCA` nil. `Build` erzeugt v2, wenn `ServerCA` nil
  ist, sonst v1.
- `cases.json`: neue gültige und ungültige v2-Fälle; `expect.caSHA256` gibt es
  schon (hex) und gilt für beide Versionen.

### Agent und Betrieb (kein Code im Agenten)

Befund der Builder-Prüfung: Kein Betrieb nutzt cert-manager. GKE-Staging holt
`kube-pulse-tls` per ESO aus openBao (`cluster/gcp/kube-pulse/tls`, nur
`tls.crt`/`tls.key`), docs/deploy.md und docker-lab legen das Secret per
`kubectl create secret tls` an. Ein `ca.crt` im TLS-Secret gibt es also nirgends.

Deshalb der einfachere Weg: **Der Betreiber hängt die Server-CA an `tls.crt` an**
(Leaf, dann CA). `tls.LoadX509KeyPair` lädt die ganze Kette und der Agent sendet
sie unverändert auf beiden Listenern; der `CertReloader` lädt sie beim Wechsel
neu. Agent und Chart bleiben unverändert, alte Apps und die CLI stört die
längere Kette nicht.

- GKE-Staging: Leaf (direkt von der Server-CA signiert, per `openssl s_client`
  geprüft) + `~/kube-pulse-gke-staging/server-ca.crt` (die CA aus dem heutigen
  v1-Link) nach openBao `cluster/gcp/kube-pulse/tls` schreiben; ESO holt es
  binnen 1 h, der Agent lädt es ohne Neustart. TLS endet im Agenten (Traefik
  SNI-Passthrough), die App sieht also die Kette des Agenten.
- `docs/deploy.md` und `hack/dev/docker-lab.sh`: `tls.crt` = Leaf + Server-CA,
  mit Hinweis, dass v2-Links das brauchen.
- Fehlt die CA in der Kette, scheitern nur v2-Links (mit eigener Meldung, s. u.);
  v1-Links funktionieren weiter.

### CLI

- `kubepulse setup-link` erzeugt standardmäßig v2 (Fingerabdruck aus
  `--server-ca`). `--embed-ca` erzeugt v1 wie bisher (für ältere App-Builds).
- Ausgabe nennt weiter den Fingerabdruck.

### Apps (iOS und Android gleich)

- Parser kennt v1 und v2. `ClusterConfig.serverCADER` bleibt das gespeicherte
  Feld. Neu im ausstehenden Cluster: der erwartete Fingerabdruck; bei v2 ist die
  CA noch leer.
- Bestätigungsseite zeigt den Fingerabdruck wie heute (bei v2 direkt aus dem Link).
- „Weiter zur Anmeldung“: Ist die CA leer, holt die App sie zuerst:
  - TLS-1.3-Verbindung zur **Enroll-Adresse** (kein Client-Zertifikat nötig).
  - Aus der vom Server gesendeten Kette das Zertifikat suchen, dessen SHA-256
    über die DER-Bytes gleich dem Fingerabdruck ist. Es muss eine CA sein
    (BasicConstraints CA:true).
  - Das Leaf muss gegen genau diese CA (als einziger Anker) gültig sein,
    einschließlich Hostname der Enroll-Adresse.
  - Erst dann wird die CA in die Konfiguration übernommen; ab hier läuft alles
    wie bei v1 (Speichern, Login, Enroll).
  - Keine Verbindungsdaten werden über diesen Kanal gesendet (nur Handshake,
    dann schließen).
- Fehler mit eigener Meldung, Cluster wird nicht gespeichert:
  - Kette enthält keine passende CA (Betreiber hat die CA nicht angehängt):
    „Der Agent schickt seine CA nicht mit. Bitte einen Link mit eingebetteter CA
    verwenden oder den Agent aktualisieren.“
  - Eine CA ist in der Kette, aber keine mit passendem Fingerabdruck, oder das
    Leaf ist nicht von ihr signiert: „Die Server-CA passt nicht zum Link.“
    (möglicher Angriff; kein „Erneut versuchen“, der ausstehende Cluster wird
    verworfen)
  - Netzwerkfehler: wie heute „Server nicht erreichbar“, erneut versuchen geht.
- Fortschritt: neuer erster Schritt „Server prüfen“ in der bestehenden Anzeige.

### Rollout-Reihenfolge

1. GKE-Staging: CA an `tls.crt` in openBao anhängen (nur nach Marcos OK),
   prüfen per `openssl s_client -showcerts` (zwei Zertifikate).
2. Apps (iOS-Build und Android-versionCode neu), CLI.
3. Neuen v2-QR für GKE-Staging erzeugen.

## Sicherheit

- Abgleich über den SHA-256 der kompletten CA-DER-Bytes; 256 Bit, keine
  Kürzung.
- Die geholte CA ersetzt nichts Bestehendes und wird nur bei der Einrichtung
  geholt; spätere Verbindungen nutzen die gespeicherte CA.
- Der Link kommt wie bisher über einen vertrauenswürdigen Kanal (QR vom Admin);
  das Vertrauen ist gleich stark wie bei v1, weil der Fingerabdruck die CA
  eindeutig festlegt.
- `sicherheits-review` vor dem PR (Anmeldung/TLS).

## Dem Builder überlassen

- Wie die Apps die Kette abgreifen (iOS: Verify-Block von Network.framework bzw.
  `sec_protocol_options_set_verify_block`; Android: eigener `X509TrustManager`
  für genau diese eine Verbindung).
- Teststruktur im Detail (Test zuerst, je Verhalten ein Test).
- Wortlaut der Texte (DE/EN), angelehnt an die bestehenden.
