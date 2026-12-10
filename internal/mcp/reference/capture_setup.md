# Routing traffic

Sniffy captures traffic through a proxy. To begin, configure the target client to use Sniffy's listening address.

The default port is `8080`. You can change it under Settings - Proxy & Network - Listen Port; the change takes effect after you restart the app. In headless mode, pass `-port`.

Sniffy identifies the protocol automatically, so one listening port handles all of these:

| What the client sends        | What Sniffy does                                      |
| ---------------------------- | ----------------------------------------------------- |
| An HTTP request line         | Acts as an HTTP proxy, recording request and response |
| `CONNECT`                    | Decrypts (MITM) or tunnels, per the decryption scope  |
| An HTTP Upgrade to WebSocket | Records the handshake and every frame after it        |
| A SOCKS5 handshake           | Acts as a SOCKS5 proxy                                |

## System proxy

Click **Enable system proxy** in the proxy bar to point the system HTTP/HTTPS proxy at Sniffy. Applications and browsers that follow those settings will route requests through it.

Platform support:

- **macOS**: Configures HTTP/HTTPS proxies and bypass domains for all enabled network services.
- **Windows**: Updates the system WinINet proxy settings.
- **Linux**: Supports GNOME. For other desktop environments, configure the proxy manually or use environment variables.

If the system already uses a manual proxy or a PAC file (such as one set by your company network), Sniffy takes it over while the system proxy is on, and the original settings don't apply during that time. On Windows, "Automatically detect settings" is also turned off during that time. For sites that can only be reached through your company proxy, such as intranet sites, set the company proxy as the [upstream proxy](#upstream-proxy).

Turning it off or quitting Sniffy restores the original manual proxy, PAC file, and "Automatically detect settings", or the "no proxy" setting if no proxy was configured before. Proxy settings you change yourself in system settings while it's on are left as they are. To have it enabled on every launch, turn on Settings - Proxy & Network - Auto-enable at Startup.

Caution:
While the system proxy is enabled, applications that use it connect through Sniffy. Disable it after debugging; if the settings remain after Sniffy exits, those applications may lose network access.

## Configuring one program

To capture a single program, or when a program ignores the system setting, point it at the proxy directly.

Browsers can use an extension (such as SwitchyOmega) or a launch flag:

```bash
google-chrome --proxy-server="http://127.0.0.1:8080"
```

Command-line tools usually read environment variables:

```bash
export http_proxy=http://127.0.0.1:8080
export https_proxy=http://127.0.0.1:8080
curl https://example.com
```

When accessing HTTPS through Sniffy, `curl` may need `--cacert` to specify the Sniffy root certificate. The example below uses the Linux path; see the [Configuration reference](https://gosniffy.com/en/docs/configuration/) for the configuration directory on other platforms.

```bash
curl --proxy http://127.0.0.1:8080 \
  --cacert ~/.config/sniffy/certificates/sniffy-ca.crt \
  https://example.com
```

Proxy configuration varies by runtime; these clients may not follow system proxy settings:

| Runtime | How to configure                                                               |
| ------- | ------------------------------------------------------------------------------ |
| Node.js | `undici`'s `EnvHttpProxyAgent` reads `HTTP_PROXY` / `HTTPS_PROXY`; `NODE_EXTRA_CA_CERTS` for the certificate |
| Python  | `requests` reads `HTTP_PROXY` / `HTTPS_PROXY`; `REQUESTS_CA_BUNDLE` for the certificate |
| Go      | `net/http` reads environment variables via `ProxyFromEnvironment`                |
| Java    | `-Dhttp.proxyHost` / `-Dhttps.proxyHost`; the certificate goes into the JVM keystore |

## SOCKS5

Set the client's SOCKS5 proxy to `127.0.0.1:8080`. SOCKS5 and HTTP proxy connections use the same listening port.

SOCKS5 is useful for programs that speak SOCKS but not HTTP proxying. HTTP / HTTPS traffic arriving over SOCKS5 goes through the same pipeline, so decryption scope, rules, and plugins all apply.

Other TCP traffic, such as SSH or database connections, is forwarded as-is and not recorded. HTTPS clients that do not announce an application protocol (ALPN) in the handshake, such as Java's HttpsURLConnection, are decrypted only on port 443; on other ports these connections are forwarded as-is. Only TCP connections are supported; UDP is not relayed over SOCKS5.

## Capturing another machine or a phone

Sniffy listens on `0.0.0.0` by default, so other devices on your network can reach it. Set their proxy server to the LAN address of the machine running Sniffy, with port `8080`.

The network menu in the proxy bar lists every usable LAN address. If both Wi-Fi and Ethernet are connected, you will see more than one; pick the one on the same subnet as the device.

Phones also need the root certificate; see [Phones and remote clients](https://gosniffy.com/en/docs/mobile/).

## Capture scope

A capture scope profile decides which traffic Sniffy captures. Each profile has two parts:

- **Apps**: all apps, only the selected apps, or all apps except the selected ones.
- **Hosts**: an optional host allowlist, written like the HTTPS decryption scope: `*.example.com` matches both the bare domain and its subdomains. Leave it empty for no host limit.

Only traffic that meets both conditions is decrypted, passed through rules and plugins, and recorded. Traffic outside the scope is forwarded unchanged: it isn't decrypted or recorded, and throttling doesn't apply to it. The proxy port, the system proxy and the virtual network interface all follow the active profile. The built-in profile "All" has no limits and can't be changed or deleted.

Switch profiles from the "Capture Scope" menu in the toolbar or from the tray menu. Choose "Manage Profiles…" in that menu to create, edit and delete profiles. You can also right-click a session and choose "Capture Only This App" or "Don't Capture This App" to change the active profile; when the active profile is "All", a new profile named after the app is created and becomes active.

Notes:

- Devices on your network that connect through the proxy port can't be matched to an app, so only the host allowlist applies to them.
- When the profile has a host allowlist and the system proxy is on, the system proxy switches to a PAC file served by Sniffy, so hosts outside the allowlist connect directly without going through Sniffy. Programs that don't read PAC files aren't captured then; configure them manually or use the virtual network interface. A PAC file the system already used (such as one set by your company network) is restored when you turn off the system proxy.
- Switching profiles affects new connections only. Connections that are already open keep the profile they started with.

## Proxy authentication

When the proxy is accessible on your LAN, enable username and password authentication under Settings - Proxy & Network - Sniffy Proxy Authentication to restrict access. HTTP proxy clients must provide Basic credentials or receive `407 Proxy Authentication Required`; SOCKS5 clients must authenticate with the same username and password, or the connection is refused.

Both username and password are required. The password is stored in `config.json` in the configuration directory (mode `0600`). The API never returns it in plaintext and only reports whether it is set, through the `proxyPasswordSet` boolean.

Caution:
Android's manual Wi-Fi proxy settings typically have no username or password fields. When using this connection method, disable Sniffy proxy authentication and restrict proxy port access to a trusted network.

## Upstream proxy

When you need to go out through a corporate gateway or another proxy, set its address under Settings - Proxy & Network - Upstream Proxy, for example `http://gateway.example.com:3128`. Everything Sniffy forwards then takes that extra hop.

If the upstream proxy requires authentication, turn on "Username and Password" and enter its credentials. The password is stored in `config.json`; API responses expose only `upstreamPasswordSet` and remove embedded credentials from the upstream URL.

Upstream proxy changes apply immediately to new connections without restarting.

## Throttling

Settings - Proxy & Network - Network Throttle limits **each connection in each direction** in KiB/s, to reproduce timeouts, retries, and load-order problems on slow networks. The range is 1–1048576 KiB/s, default 128.

Changes apply to existing connections immediately, without reconnecting.

## Pausing recording

The **Pause** button in the proxy bar stops recording new traffic while the proxy continues listening and forwarding. Click **Resume** to start recording again.

To stop forwarding too, quit the app; if the system proxy is on, turn it off first.

## Session capacity

The traffic list keeps a bounded number of recent sessions in memory and drops the oldest beyond that. The limit is set by `maxFlows` (see the [Configuration reference](https://gosniffy.com/en/docs/configuration/)).

With `largeBodyPassthrough` enabled, eligible large response bodies are forwarded as they arrive and saved to the cache directory, and the detail view reads them on demand. `largeBodyKiB` sets the size threshold. Plugins can read and modify only the headers of these responses; to rewrite the full body, disable the option.

# HTTPS and the root certificate

Sniffy inspects HTTPS traffic using a man-in-the-middle (MITM) proxy. The client establishes a TLS connection to Sniffy, which opens a separate TLS connection to the destination server. The client must trust Sniffy's root certificate to accept the certificates it signs for destination hosts.

Before using HTTPS decryption:

- Install and trust the root certificate on the clients you want to debug. Clients that verify certificates reject intercepted connections if they do not trust it.
- The root certificate's private key stays on your machine (`certificates/` in the configuration directory, mode `0700`). Anyone who obtains it can issue certificates for any domain that your machine will trust. **Don't share it.**

## Installing the root certificate

On first launch Sniffy generates `certificates/sniffy-ca.crt` and `sniffy-ca.key` in the configuration directory. Click **Certificates** in the icon rail, or choose **Certificates → Root Certificate Guide** in the top menu, and follow the guide for your platform.

### macOS

Click "Install to This Machine" and confirm the system authorization prompt. The certificate goes into **your login keychain** and is marked as a trusted root.

The trust setting applies to the current user. On a shared machine, install the certificate separately for each user who needs it.

To install manually, download the `.crt` and double-click it to import it into Keychain Access. Open Sniffy Root CA, expand "Trust", and set "When using this certificate" to "Always Trust". Close the window and enter your password to confirm.

### Windows

Click "Install to This Machine" and approve the UAC prompt. The certificate goes into the local machine's "Trusted Root Certification Authorities" store.

Manual install: download the `.crt`, double-click it - Install Certificate - store location "Local Machine" - place it in "Trusted Root Certification Authorities" - Finish. Restart your browser afterwards.

### Linux

"Install to This Machine" uses `pkexec` to gain root privileges, copies the certificate into your distribution's CA anchor directory, and rebuilds the trust store:

| Distribution            | Anchor directory                            | Rebuild command           |
| ----------------------- | ------------------------------------------- | ------------------------- |
| Debian / Ubuntu         | `/usr/local/share/ca-certificates`          | `update-ca-certificates`  |
| RHEL / Fedora / CentOS  | `/etc/pki/ca-trust/source/anchors`          | `update-ca-trust extract` |
| Arch / Manjaro          | `/etc/ca-certificates/trust-source/anchors` | `update-ca-trust extract` |
| openSUSE                | `/etc/pki/trust/anchors`                    | `update-ca-certificates`  |

Some Linux browsers use separate NSS certificate stores. Installation attempts to update `~/.pki/nssdb` and `cert9.db` in each Firefox profile. If `certutil` is missing (`libnss3-tools` on Debian-based systems) or a database is locked, this step may be skipped. Import the certificate manually in the browser settings if needed.

If `pkexec` is unavailable, install manually using the table above. On other distributions, add the Sniffy root using whatever certificate management tools they provide.

### iOS / Android

The device needs to be on the same network as your machine and have its Wi-Fi proxy pointed at your LAN address. The root certificate installation dialog has step-by-step guides for both systems, including QR codes for the profile or certificate download. Full walkthrough in [Phones and remote clients](https://gosniffy.com/en/docs/mobile/).

## Scoping decryption

By default every host is decrypted. You can narrow this under Settings - HTTPS Decryption. Hosts outside the scope pass through as CONNECT tunnels: you still see the destination host and byte counts, but not the content.

| Scope           | Behavior                                   |
| --------------- | ------------------------------------------ |
| All Hosts       | Decrypt everything                         |
| Allowlist Only  | Decrypt only listed hosts, tunnel the rest |
| Except Denylist | Tunnel listed hosts, decrypt the rest      |

Enter one host per line. `*` wildcards are supported: `*.example.com` matches both the bare domain `example.com` and its subdomains.

Narrowing the scope is the first thing to try when:

- An app uses **certificate pinning**. Add its domains to the denylist so they are forwarded through a tunnel.
- The traffic involves banking, payments, or corporate SSO, and you don't want it stored in plaintext in the capture log.
- You only need to decrypt a few specific domains. List them in the allowlist.

Turning off "Enable HTTPS MITM" disables decryption entirely; every HTTPS connection becomes a tunnel.

## Importing and exporting the root certificate

**Export** lets you use the same root certificate on another device or in another tool. The **Certificates → Export Root Certificate** menu offers PEM, CRT, DER, PKCS#12, and PEM Bundle. PKCS#12 and PEM Bundle include the private key; PKCS#12 requires a password.

**Import** switches Sniffy to an existing CA, such as a test CA shared by your team. PEM bundles and password-protected PKCS#12 files are supported. The imported CA takes effect immediately without a restart. Clients must trust it.

**Regenerate** replaces the root certificate and private key that Sniffy uses. Client devices keep trusting the old certificate until you remove it, so on each client, install and trust the new certificate, remove the old one, and restart the browser.

## Server certificates for specific domains

Under **Settings → HTTPS Decryption → Import Server Certificate**, import a domain's certificate and private key. Sniffy presents that certificate to clients connecting to matching hosts. Clients must trust its issuer chain, and the certificate must pass hostname, validity, and other verification checks.

Matching hosts are read from the certificate's SAN, falling back to CN when SAN is absent. Certificates and private keys are stored in `servercerts.json` in the configuration directory.

## Outbound certificate verification

When connecting to an upstream HTTPS / WSS server, Sniffy verifies the certificate chain, hostname, and validity period by default. Verification failures stop forwarding and are recorded as errors. For CONNECT tunnels that pass through without decryption, the client verifies the origin certificate directly.

Trusting Sniffy's root on a client only makes that client accept certificates signed by Sniffy. It does not make Sniffy accept arbitrary origin certificates.

If an internal test environment uses self-signed certificates, import the origin CA into the trust store of the system running Sniffy, then restart Sniffy. To skip verification temporarily, list the specific hosts in `config.json` in the configuration directory (its location is given in the [Configuration reference](https://gosniffy.com/en/docs/configuration/)):

```json
{
  "tlsInsecureHosts": ["dev.example.test", "127.0.0.1"]
}
```

The list is empty by default. Entries must be exact hostnames or IPs, without ports, URLs, wildcards, or leading or trailing whitespace. Subdomains are not matched. Hostnames are case-insensitive and may have one trailing dot; entries are normalized, deduplicated, and sorted when saved. Quit Sniffy before editing the file by hand.

Use exceptions only in a controlled debugging environment. Listed hosts skip outbound certificate verification, exposing those connections to server impersonation.

While Sniffy is running, apply a configuration patch through `PUT` or `POST /api/config`. Set `SNIFFY_API_TOKEN` to the service's token (see [Authentication and security](https://gosniffy.com/en/docs/api/auth/)), then configure an exception:

```bash
curl -X PUT http://127.0.0.1:8888/api/config \
  -H "Authorization: Bearer $SNIFFY_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"tlsInsecureHosts":["dev.example.test"]}'
```

To remove all exceptions:

```bash
curl -X PUT http://127.0.0.1:8888/api/config \
  -H "Authorization: Bearer $SNIFFY_API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"tlsInsecureHosts":[]}'
```

An invalid list submitted through the API leaves the current list unchanged; loading an invalid list from disk clears the exceptions. Changes and removals apply to new requests and connections. Requests already in progress continue, and established long-lived connections, such as WSS, must reconnect. See the [Management API reference](https://gosniffy.com/en/docs/api/config/) for details.

## Removing the root certificate

When you stop using Sniffy, remove its root certificate from your devices' trust stores and delete the locally stored private key.

- **macOS** — open Keychain Access, find Sniffy Root CA in the login keychain, and delete it.
- **Windows** — run `certmgr.msc` (or `certlm.msc` for the local machine store) and delete Sniffy Root CA under Trusted Root Certification Authorities - Certificates.
- **Linux** — delete `sniffy-ca.crt` from the anchor directory and re-run your distribution's rebuild command. For browser NSS databases, remove the certificate separately in the browser's certificate settings.
- **iOS** — go to Settings - General - VPN & Device Management and remove the profile.
- **Android** — go to Settings - Security - Encryption & credentials - User credentials and remove the certificate.

Then delete the `certificates/` directory from the configuration directory.
