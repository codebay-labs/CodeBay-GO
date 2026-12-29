import com.codebay.chat.RelayE2ee;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.security.cert.X509Certificate;
import java.util.Map;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

/** Exercises the real Android RelayE2ee Kotlin client against a live Go relay tunnel. */
public class KotlinRelayProbe {
    public static void main(String[] args) throws Exception {
        String endpoint = args[0];
        String fingerprint = args[1];
        TrustManager[] trustAll = new TrustManager[] {
            new X509TrustManager() {
                public void checkClientTrusted(X509Certificate[] chain, String authType) {}
                public void checkServerTrusted(X509Certificate[] chain, String authType) {}
                public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
            }
        };
        SSLContext context = SSLContext.getInstance("TLS");
        context.init(null, trustAll, new SecureRandom());
        SSLContext.setDefault(context);

        String payload = "x".repeat(140000);
        var probe = RelayE2ee.INSTANCE.execute(
            endpoint, fingerprint, "testtoken", "probe", Map.of("text", payload), 5000, 8000);
        if (probe.getStatus() != 201 || probe.getBody().length != 140000) {
            throw new Exception("probe response " + probe.getStatus() + " " + probe.getBody().length);
        }
        for (byte b : probe.getBody()) {
            if (b != 'y') throw new Exception("probe body corrupted");
        }

        var pair = RelayE2ee.INSTANCE.execute(
            endpoint, fingerprint, "testtoken", "pair", Map.of(), 5000, 8000);
        String pairBody = new String(pair.getBody(), StandardCharsets.UTF_8);
        if (pair.getStatus() != 200 || !pairBody.equals("{\"ok\":true}") ||
            !"no-store".equals(pair.getHeaders().get("cache-control"))) {
            throw new Exception("pair response " + pair.getStatus() + " " + pairBody);
        }
        RelayE2ee.INSTANCE.requestJson(
            endpoint, fingerprint, "testtoken", "pair", Map.of(), 5000, 8000);

        var denied = RelayE2ee.INSTANCE.execute(
            endpoint, fingerprint, "testtoken", "denied", Map.of(), 5000, 8000);
        if (denied.getStatus() != 401) {
            throw new Exception("denied status " + denied.getStatus());
        }
        boolean rejected = false;
        try {
            RelayE2ee.INSTANCE.requestJson(
                endpoint, fingerprint, "testtoken", "denied", Map.of(), 5000, 8000);
        } catch (Exception error) {
            Throwable cause = error;
            while (cause != null) {
                if (cause.getClass().getSimpleName().equals("HttpFailure")) {
                    rejected = true;
                    break;
                }
                cause = cause.getCause();
            }
        }
        if (!rejected) throw new Exception("non-2xx requestJson was accepted");
    }
}
