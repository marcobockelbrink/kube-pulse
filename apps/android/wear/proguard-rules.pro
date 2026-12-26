# R8 rules of the watch app. Compose, OkHttp and play-services-wearable bring their own consumer rules; our own code is
# never accessed via reflection (the watch's JSON is built without serializer classes).

# FaceCrashGuard recognizes errors of this library by the class name in the stack trace.
-keepnames class androidx.wear.watchface.complications.datasource.**
