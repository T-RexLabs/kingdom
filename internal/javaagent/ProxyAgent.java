package kingdom.sandbox;

import java.lang.instrument.Instrumentation;
import java.net.Authenticator;
import java.net.PasswordAuthentication;
import java.net.URI;

/**
 * Points a sandboxed JVM at the command's proxy, for https and plain http.
 * JVMs ignore HTTPS_PROXY and take proxy credentials only from an
 * Authenticator, so Kingdom loads this agent through JAVA_TOOL_OPTIONS, which
 * names only the agent: the JVM prints that variable, so the credential stays
 * in HTTPS_PROXY.
 *
 * <p>Modelled on Anthropic sandbox-runtime's proxy agent (Apache-2.0). Compiled
 * with --release 8 so every JVM a command starts can load it.
 */
public final class ProxyAgent {
  private ProxyAgent() {}

  public static void premain(String args, Instrumentation instrumentation) {
    try {
      install(System.getenv("HTTPS_PROXY"));
    } catch (RuntimeException e) {
      // The JVM must start even if the proxy can't be configured.
      System.err.println("Kingdom proxy agent: " + e.getMessage());
    }
  }

  static void install(String proxy) {
    if (proxy == null || proxy.isEmpty()) {
      return;
    }
    URI uri = URI.create(proxy);
    String userInfo = uri.getRawUserInfo();
    int colon = userInfo == null ? -1 : userInfo.indexOf(':');
    if (!"http".equals(uri.getScheme()) || uri.getHost() == null || uri.getPort() < 1 || colon < 1) {
      throw new IllegalArgumentException("HTTPS_PROXY is not an authenticated http://host:port URL");
    }
    final String host = uri.getHost();
    final int port = uri.getPort();
    final String user = decode(userInfo.substring(0, colon));
    final char[] password = decode(userInfo.substring(colon + 1)).toCharArray();
    for (String scheme : new String[] {"https", "http"}) {
      System.setProperty(scheme + ".proxyHost", host);
      System.setProperty(scheme + ".proxyPort", Integer.toString(port));
    }
    // An allowed app on this machine is reached directly, as NO_PROXY says.
    System.setProperty("http.nonProxyHosts", "localhost|127.0.0.1|[::1]");
    // Java refuses Basic credentials for CONNECT tunnels unless these are empty.
    System.setProperty("jdk.http.auth.tunneling.disabledSchemes", "");
    System.setProperty("jdk.http.auth.proxying.disabledSchemes", "");
    Authenticator.setDefault(new Authenticator() {
      @Override
      protected PasswordAuthentication getPasswordAuthentication() {
        // Only the proxy itself receives the credential.
        if (getRequestingPort() == port && host.equalsIgnoreCase(getRequestingHost())) {
          return new PasswordAuthentication(user, password.clone());
        }
        return null;
      }
    });
  }

  private static String decode(String value) {
    try {
      return java.net.URLDecoder.decode(value.replace("+", "%2B"), "UTF-8");
    } catch (java.io.UnsupportedEncodingException e) {
      throw new IllegalStateException(e);
    }
  }
}
