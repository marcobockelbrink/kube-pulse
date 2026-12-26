# R8 rules of the app. grpc-okhttp, protobuf-lite and Firebase bring their own consumer rules.
#
# protobuf-lite: generated messages access their fields via reflection.
-keepclassmembers class * extends com.google.protobuf.GeneratedMessageLite {
    <fields>;
}

# gRPC: grpc-java 1.75.0 documents no app rules in its README; the libraries ship
# their own rules. From the Android example app (android-interop-testing/proguard-rules.pro,
# https://github.com/grpc/grpc-java/blob/v1.75.0/android-interop-testing/proguard-rules.pro)
# only this is relevant for the app (optional compile-time annotations, not needed at runtime):
-dontwarn com.google.errorprone.annotations.**
