# Only for the R8 smoke test (-Pkp.r8Smoke, see R8SmokeTest). Never in the normal release.
#
# No keep rule for the app classes (io.github.marcobockelbrink.kubepulse.**): the UI uses
# AgentChannel, GrpcPulseSource, DeviceKeys and the message classes itself, R8 treats them as in
# the real release. Deliberately NOT kept: kubepulse.v1.** (protobuf-lite) and com.google.protobuf.** –
# exactly what the test checks.
#
# App API that only the test calls this way (the app itself does not use it in this form, otherwise R8
# removes or inlines it):
# - Device key without the hardware requirement (the emulator keystore can be pure software); the app
#   only uses DeviceKeys().
# - The getter of the public key (the app reads the field, R8 inlines the getter).
-keepclassmembers class io.github.marcobockelbrink.kubepulse.security.DeviceKeys {
    <init>(boolean);
}
-keepclassmembers class io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial {
    java.security.interfaces.ECPublicKey getPublicKey();
}
# - The test's entry points into the connection path (the app only calls them from lambdas, where R8 inlines
#   or removes them) and the getters it checks on the result. Everything behind them (PinnedTls, gRPC,
#   protobuf-lite, PulseMapper) is left to R8 as in the real release.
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

# What only the test itself calls (test server, test PKI, runBlocking). These classes are in the
#    app APK and missing from the test APK; without a rule R8 removes them because the app does not use them.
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
# The test runner (androidx.test) uses androidx.tracing from the app APK.
-keep class androidx.tracing.** { *; }
