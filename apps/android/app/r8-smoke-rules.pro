# Nur für den R8-Rauchtest (-Pkp.r8Smoke, siehe R8SmokeTest). Nie im normalen Release.
#
# Keine Keep-Regel für die App-Klassen (io.github.marcobockelbrink.kubepulse.**): die Oberfläche nutzt
# AgentChannel, GrpcPulseSource, DeviceKeys und die Nachrichtenklassen selbst, R8 behandelt sie wie im
# echten Release. Bewusst NICHT behalten: kubepulse.v1.** (protobuf-lite) und com.google.protobuf.** –
# genau die prüft der Test.
#
# App-API, die so nur der Test aufruft (die App selbst nutzt sie nicht in dieser Form, R8 entfernt bzw.
# inlinet sie sonst):
# - Geräteschlüssel ohne Hardware-Pflicht (der Emulator-Keystore kann reine Software sein); die App nutzt
#   nur DeviceKeys().
# - Der Getter des öffentlichen Schlüssels (die App liest das Feld, R8 inlinet den Getter).
-keepclassmembers class io.github.marcobockelbrink.kubepulse.security.DeviceKeys {
    <init>(boolean);
}
-keepclassmembers class io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial {
    java.security.interfaces.ECPublicKey getPublicKey();
}
# - Die Einstiege des Tests in den Verbindungsweg (die App ruft sie nur aus Lambdas, R8 inlinet bzw. entfernt
#   sie dort) und die Getter, die er am Ergebnis prüft. Alles dahinter (PinnedTls, gRPC, protobuf-lite,
#   PulseMapper) bleibt R8 überlassen wie im echten Release.
-keep class io.github.marcobockelbrink.kubepulse.agent.ClientIdentity {
    <init>(java.util.List, java.security.PrivateKey);
}
-keep class io.github.marcobockelbrink.kubepulse.agent.GrpcPulseSource {
    <init>(kotlin.jvm.functions.Function0);
    *** open(java.lang.String, kotlin.coroutines.Continuation);
}
-keep class io.github.marcobockelbrink.kubepulse.agent.AgentChannel {
    public static *** INSTANCE;
    public *** open(java.lang.String, byte[], io.github.marcobockelbrink.kubepulse.agent.ClientIdentity);
}
-keep class io.github.marcobockelbrink.kubepulse.core.PulseSnapshot {
    *** getStatus();
    *** getPodsTotal();
    *** getNotReadyNodes();
    *** getIntervalSeconds();
    *** getAgentVersion();
    *** getProtocolLevel();
    *** getMinAppLevel();
}
-keep class io.github.marcobockelbrink.kubepulse.core.NotReadyNode {
    *** getName();
}

# Was nur der Test selbst aufruft (Test-Server, Test-PKI, runBlocking). Diese Klassen liegen in der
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
