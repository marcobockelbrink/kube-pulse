# R8-Regeln der App. grpc-okhttp, protobuf-lite und Firebase bringen eigene Consumer-Regeln mit.
#
# protobuf-lite: generierte Nachrichten greifen per Reflection auf ihre Felder zu.
-keepclassmembers class * extends com.google.protobuf.GeneratedMessageLite {
    <fields>;
}

# gRPC: grpc-java 1.75.0 dokumentiert keine App-Regeln im README; die Bibliotheken liefern
# ihre Regeln selbst mit. Aus der Android-Beispiel-App (android-interop-testing/proguard-rules.pro,
# https://github.com/grpc/grpc-java/blob/v1.75.0/android-interop-testing/proguard-rules.pro)
# ist nur dies für die App relevant (optionale Compile-Annotationen, nicht zur Laufzeit nötig):
-dontwarn com.google.errorprone.annotations.**
