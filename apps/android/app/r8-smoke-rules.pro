# Nur für den R8-Rauchtest (-Pkp.r8Smoke, siehe R8SmokeTest). Nie im normalen Release.
#
# 1. Eigene Klassen erreichbar machen: bis Task 10 ruft die Oberfläche AgentChannel/GrpcPulseSource
#    noch nicht auf, R8 würde sie samt gRPC und Nachrichtenklassen entfernen. Bewusst NICHT
#    behalten: kubepulse.v1.** (protobuf-lite) und com.google.protobuf.** – genau die prüft der Test.
-keep class io.github.marcobockelbrink.kubepulse.** { *; }

# 2. Was nur der Test selbst aufruft (Test-Server, Test-PKI, runBlocking). Diese Klassen liegen in der
#    App-APK, der Test-APK fehlen sie; ohne Regel entfernt R8 sie, weil die App sie nicht nutzt.
-keep class kotlin.** { *; }
-keep class kotlinx.** { *; }
-keep class okhttp3.** { *; }
-keep class okio.** { *; }
-keep class io.grpc.BindableService { *; }
-keep class io.grpc.MethodDescriptor** { *; }
-keep class io.grpc.ServerServiceDefinition** { *; }
-keep class io.grpc.ServerInterceptor** { *; }
-keep class io.grpc.ServerCall** { *; }
-keep class io.grpc.Server { *; }
-keep class io.grpc.ServerCredentials { *; }
-keep class io.grpc.Metadata** { *; }
-keep class io.grpc.stub.ServerCalls** { *; }
-keep class io.grpc.stub.StreamObserver { *; }
-keep class io.grpc.okhttp.OkHttpServerBuilder { *; }
-keep class io.grpc.okhttp.SslSocketFactoryServerCredentials$ServerCredentials { *; }
-keep class io.grpc.okhttp.internal.ConnectionSpec** { *; }
-keep class io.grpc.okhttp.internal.CipherSuite { *; }
-keep class io.grpc.okhttp.internal.TlsVersion { *; }
# Der Test-Runner (androidx.test) nutzt androidx.tracing aus der App-APK.
-keep class androidx.tracing.** { *; }
