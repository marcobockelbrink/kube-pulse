# R8-Regeln der Uhr-App. Compose, OkHttp und play-services-wearable bringen eigene Consumer-Regeln mit; eigener Code wird
# nirgends per Reflection angesprochen (das JSON der Uhr entsteht ohne Serializer-Klassen).

# FaceCrashGuard erkennt Fehler dieser Bibliothek am Klassennamen im Verlauf.
-keepnames class androidx.wear.watchface.complications.datasource.**
