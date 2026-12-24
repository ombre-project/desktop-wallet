package browser

// firefoxSettings is the user.js of the wallet's profile. The address that the window reaches goes into it.
const firefoxSettings = `// Written by Ombre's desktop wallet, for its own window only.

// Private windows only: Firefox writes down neither what the page shows nor what is typed into it.
user_pref("browser.privatebrowsing.autostart", true);
user_pref("browser.sessionstore.resume_from_crash", false);
user_pref("signon.rememberSignons", false);

// Everything but the wallet goes to a proxy that does not exist: also what is on this computer, and what Firefox asks for
// itself, which could go around a proxy that does not work (failover_direct, allow_bypass).
user_pref("network.proxy.type", 1);
user_pref("network.proxy.http", "127.0.0.1");
user_pref("network.proxy.http_port", 9);
user_pref("network.proxy.ssl", "127.0.0.1");
user_pref("network.proxy.ssl_port", 9);
user_pref("network.proxy.socks", "127.0.0.1");
user_pref("network.proxy.socks_port", 9);
user_pref("network.proxy.socks_remote_dns", true);
user_pref("network.proxy.allow_hijacking_localhost", true);
user_pref("network.proxy.no_proxies_on", "%s");
user_pref("network.proxy.failover_direct", false);
user_pref("network.proxy.allow_bypass", false);
user_pref("network.trr.mode", 5);
user_pref("network.dns.disablePrefetch", true);
user_pref("media.peerconnection.enabled", false);

// What Firefox would ask others for on its own.
user_pref("network.captive-portal-service.enabled", false);
user_pref("network.connectivity-service.enabled", false);
user_pref("datareporting.healthreport.uploadEnabled", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("app.normandy.enabled", false);
user_pref("dom.push.connection.enabled", false);
user_pref("extensions.update.enabled", false);
user_pref("extensions.systemAddon.update.enabled", false);

// No extensions from outside this profile, and no welcome pages in place of the wallet.
user_pref("extensions.enabledScopes", 1);
user_pref("browser.aboutwelcome.enabled", false);
user_pref("browser.preonboarding.enabled", false);
user_pref("termsofuse.bypassNotification", true);
user_pref("datareporting.policy.dataSubmissionPolicyBypassNotification", true);
user_pref("browser.startup.homepage_override.mstone", "ignore");
user_pref("browser.startup.page", 0);
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("browser.translations.enable", false);
user_pref("toolkit.startup.max_resumed_crashes", -1);
`
