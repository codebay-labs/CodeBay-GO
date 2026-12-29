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

        // Read paths pass a null payload and must use GET with no request body.
        var inbox = RelayE2ee.INSTANCE.execute(
            endpoint, fingerprint, "testtoken", "inbox", null, 5000, 8000);
        if (inbox.getStatus() != 200 ||
            !new String(inbox.getBody(), StandardCharsets.UTF_8).equals("{\"inbox\":true}")) {
            throw new Exception("inbox GET response " + inbox.getStatus());
        }
        RelayE2ee.INSTANCE.requestJson(
            endpoint, fingerprint, "testtoken", "inbox", null, 5000, 8000);
        var direct = RelayE2ee.INSTANCE.execute(
            endpoint, fingerprint, "testtoken", "direct", null, 5000, 8000);
        if (direct.getStatus() != 200 ||
            !new String(direct.getBody(), StandardCharsets.UTF_8).equals("{\"direct\":true}")) {
            throw new Exception("direct GET response " + direct.getStatus());
        }
        var queryRead = RelayE2ee.INSTANCE.execute(
            endpoint, fingerprint, "testtoken", "messages?group_id=g1&topic_id=t1&before=9", null, 5000, 8000);
        if (queryRead.getStatus() != 200 ||
            !new String(queryRead.getBody(), StandardCharsets.UTF_8).startsWith("{\"messages\"")) {
            throw new Exception("messages query GET response " + queryRead.getStatus());
        }
        // Write paths keep POST with a JSON body.
        var written = RelayE2ee.INSTANCE.execute(
            endpoint, fingerprint, "testtoken", "messages",
            Map.of("group_id", "g1", "topic_id", "t1", "text", "hello"), 5000, 8000);
        if (written.getStatus() != 200 ||
            !new String(written.getBody(), StandardCharsets.UTF_8).equals("{\"written\":true}")) {
            throw new Exception("messages POST response " + written.getStatus());
        }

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
