package commands

import (
	"bytes"
	"strings"
	"testing"
	"text/template"

	"git.jabali-panel.com/shukivaknin/jabali2/internal/yaseirdomains"
)

func TestYaseirManagedWordPressHost(t *testing.T) {
	fqdn := ".sites.yaseir.site"
	for _, name := range []string{"a" + fqdn, "one-two3" + fqdn, strings.Repeat("a", 63) + fqdn} {
		if !yaseirdomains.ManagedSite(name) {
			t.Errorf("did not recognize managed domain %q", name)
		}
	}
	for _, name := range []string{
		"sites.yaseir.site", "labclient.yaseir.site", "x.y" + fqdn, "-a" + fqdn, "a-" + fqdn,
		"a" + fqdn + ".other", strings.Repeat("a", 64) + fqdn,
	} {
		if yaseirdomains.ManagedSite(name) {
			t.Errorf("recognized unrelated or invalid host %q", name)
		}
	}
}

func TestYaseirManagedWordPressVariableLength(t *testing.T) {
	longSite := vhostData{Domain: strings.Repeat("a", 63) + ".sites.yaseir.site"}
	otherSite := vhostData{Domain: strings.Repeat("a", 62) + "b.sites.yaseir.site"}
	for _, key := range []string{longSite.ManagedLogVariable(), longSite.ManagedFrontController()} {
		// Includes space for NGINX's pointer/alignment overhead in a 64-byte bucket.
		if len(key) > 36 {
			t.Fatalf("variable %q risks exceeding the NGINX hash bucket", key)
		}
	}
	if longSite.ManagedLogVariable() == otherSite.ManagedLogVariable() ||
		longSite.ManagedFrontController() == otherSite.ManagedFrontController() ||
		longSite.ManagedLogVariable() == longSite.ManagedFrontController() {
		t.Fatal("distinct domains and route purposes must use distinct variables")
	}
}

func TestYaseirManagedWordPressVhost(t *testing.T) {
	tmpl := template.Must(template.New("vhost").Parse(vhostTemplate))
	v := vhostData{
		Domain: "child.sites.yaseir.site", DocRoot: "/home/owner/domains/child.sites.yaseir.site/public_html",
		IsEnabled: true, HasPHP: true, ServeHTTPS: true, RedirectHTTPS: true,
		ManagedSite: true, ManagedWordPress: true, FPMSocket: "/run/php/jabali-owner/fpm.sock",
		SSOPHPValueParam:   "memory_limit=512M\nlog_errors=Off\nerror_log=/dev/null",
		PHPAdminValueParam: "open_basedir=/home/owner",
	}
	render := func(data vhostData) string {
		t.Helper()
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	cfg := render(v)
	port80, port443, ok := strings.Cut(cfg, "listen 443 ssl")
	if !ok {
		t.Fatal("missing HTTPS server")
	}
	for _, want := range []string{
		"root /home/owner/domains/child.sites.yaseir.site/public_html;",
		"try_files $uri $uri/ " + v.ManagedFrontController() + ";",
		"location ^~ /wordpress/jabali-sso-", "if ($host != \"child.sites.yaseir.site\")",
		"if ($request_method != GET)", "[A-Za-z0-9_-]{43}\\.php$\"", "try_files $uri =404;",
		"fastcgi_pass unix:/run/php/jabali-owner/fpm.sock;",
		"open_basedir=/home/owner", "log_errors=Off", "error_log=/dev/null",
		"access_log off;", "error_log /dev/null crit;", "fastcgi_cache off;",
		"error_page 404 = @yaseir_sso_missing;", "Cache-Control \"no-store\"", "Referrer-Policy \"no-referrer\"",
	} {
		if !strings.Contains(port443, want) {
			t.Errorf("HTTPS vhost lacks %q", want)
		}
	}
	if strings.Contains(port80, "fastcgi_pass") || !strings.Contains(port80, "location ^~ /wordpress/jabali-sso-") ||
		!strings.Contains(port80, "map $request_uri "+v.ManagedLogVariable()) ||
		!strings.Contains(port80, "~^/wordpress/ \"/wordpress/index.php?$query_string\";") ||
		!strings.Contains(port80, "location = "+yaseirdomains.ACMEProbePath) ||
		!strings.Contains(port80, "add_header "+yaseirdomains.ACMEProbeHeader+" \"child.sites.yaseir.site\" always;") ||
		!strings.Contains(port443, "access_log /var/log/nginx/child.sites.yaseir.site-access.log combined if="+v.ManagedLogVariable()+";") {
		t.Fatal("HTTP should refuse the private route without sending it to PHP")
	}
	v.ManagedWordPress = false
	managedWithoutWordPress := render(v)
	if strings.Contains(managedWithoutWordPress, v.ManagedFrontController()) || strings.Contains(managedWithoutWordPress, "fastcgi_cache off;") {
		t.Fatal("an ineligible WordPress route was enabled")
	}
	v.ManagedSite, v.Domain = false, "labclient.yaseir.site"
	if strings.Contains(render(v), "jabali-sso-") {
		t.Fatal("existing site inherited the managed site template")
	}
}
