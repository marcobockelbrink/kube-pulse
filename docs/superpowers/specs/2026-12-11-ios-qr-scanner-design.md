# iOS: QR-Scanner beim Hinzufügen (kurzer Entwurf)

## Warum
Gleichstand mit Android (Marco, 10.12.2026): Den Einrichtungs-QR direkt in der App scannen statt
über die System-Kamera. Android nutzt den Google Code Scanner im Hinzufügen-Blatt.

## Ziele / Nicht-Ziele
- Ziel: Knopf „QR-Code scannen“ im Hinzufügen-Blatt (über „Einfügen“); erkannter Code läuft durch
  dieselbe Prüfung wie ein eingefügter Link (`AppModel.add(link:)`: Bestätigung, Warnungen,
  `error.invalidLink` bei fremden Codes).
- Nicht-Ziel: Scanner auf der leeren Übersicht, andere Codes als QR, Scannen in der Demo.
- Anti-Ziel: Kamera ohne Zutun; Kontakt zum Cluster vor der Bestätigung.

## Ansätze
- **VisionKit `DataScannerViewController`** (gewählt): Apples Scanner, nur QR, keine Abhängigkeit,
  schließt nach dem ersten passenden Code.
- AVFoundation selbst gebaut: mehr Code, kein Gewinn.
- Nur System-Kamera (heute): kein Gleichstand mit Android.

## Entscheidungen
- iOS braucht die Kamera-Erlaubnis (`NSCameraUsageDescription`, de/en). Abgelehnt/gesperrt →
  Hinweis mit Knopf zu den iOS-Einstellungen; Einfügen und System-Kamera bleiben.
- Gerät ohne Scanner (`isSupported`/`isAvailable` falsch, z. B. Simulator) → Knopf fehlt.
- Mehrere Codes im Bild: ein `kubepulse:`-Link hat Vorrang, sonst der erste.
- Keine Daten erfasst; App-Datenschutz unverändert. Datenschutz-Seite und Doku nennen die Kamera.

## Dem Bauenden überlassen
Aussehen des Scanner-Blatts (Abbrechen-Knopf, kurzer Hinweis), Texte im Stil der vorhandenen.
