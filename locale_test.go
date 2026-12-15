package locale

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

const available = "en-gb,nl-nl,nl-be,en-us,en-ca,de-de,de-at,it-it,fr-fr,es-es,sv-se,zh-cn,pt-pt,pl-pl,tr-tr"

var aliases = map[string]string{
	"ca": "es", "gl": "es", "eu": "es", "ast": "es",
	"oc": "fr", "br": "fr",
	"sc":  "it",
	"gsw": "de",
	"fy":  "nl",
	"szl": "pl",
}

func provisioned(t *testing.T, locales string, aliases map[string]string) *Locale {
	t.Helper()

	m := &Locale{AvailableLocales: strings.Split(locales, ","), Aliases: aliases}
	if err := provision(m); err != nil {
		t.Fatalf("provision: %v", err)
	}
	return m
}

func provision(m *Locale) error {
	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	defer cancel()

	return m.Provision(ctx)
}

func matched(m *Locale, acceptLanguage string) string {
	return strings.ToLower(makeCleanTag(m.match(acceptLanguage)).String())
}

func TestMatchWithAliases(t *testing.T) {
	m := provisioned(t, available, aliases)

	for acceptLanguage, want := range map[string]string{
		// nothing else is available: the alias
		"ca-ES,ca;q=0.9":    "es-es",
		"ca":                "es-es",
		"ca-ES-valencia":    "es-es",
		"ast":               "es-es",
		"sc":                "it-it",
		"szl":               "pl-pl",
		"ca,ja;q=0.9":       "es-es",
		"ja,ca;q=0.9":       "es-es",
		"sc;q=0.5,ca;q=0.9": "es-es",
		// another language in the header is available: that one
		"ca,es;q=0.9,en;q=0.8":    "es-es",
		"ca,en-US;q=0.7,en;q=0.3": "en-us",
		"ca,en-GB;q=0.9":          "en-gb",
		"ca-FR,fr;q=0.9":          "fr-fr",
		"ca,en;q=0.9,fr;q=0.8":    "en-us",
		"sc,de;q=0.9":             "de-de",
		"en-US,en;q=0.9,ca;q=0.8": "en-us",
		// available languages
		"es-ES,es;q=0.9":          "es-es",
		"es-MX,es;q=0.9,en;q=0.8": "es-es",
		"pt-BR,pt;q=0.9,en;q=0.8": "pt-pt",
		"pl-PL,pl;q=0.9":          "pl-pl",
		"tr":                      "tr-tr",
		"nl-BE,nl;q=0.9":          "nl-be",
		"de-AT":                   "de-at",
		"en-CA,en;q=0.9":          "en-ca",
		// nothing available and no alias: the first locale
		"ja,ko;q=0.9":    "en-gb",
		"":               "en-gb",
		"*":              "en-gb",
		"not a header;;": "en-gb",
	} {
		if got := matched(m, acceptLanguage); got != want {
			t.Errorf("Accept-Language %q: got %s, want %s", acceptLanguage, got, want)
		}
	}
}

// An alias never takes away a language the visitor asked for.
func TestAliasesOnlyChangeTheDefault(t *testing.T) {
	with := provisioned(t, available, aliases)
	without := provisioned(t, available, nil)

	for from := range aliases {
		for _, other := range []string{"en", "es", "fr", "de", "nl", "it", "sv", "zh", "pt", "pl", "tr"} {
			for _, acceptLanguage := range []string{from + "," + other + ";q=0.9", other + "," + from + ";q=0.9"} {
				if got, want := matched(with, acceptLanguage), matched(without, acceptLanguage); got != want {
					t.Errorf("Accept-Language %q: got %s with aliases, %s without", acceptLanguage, got, want)
				}
			}
		}
	}
}

func TestMatchWithoutAliases(t *testing.T) {
	m := provisioned(t, available, nil)

	for acceptLanguage, want := range map[string]string{
		"ca-ES,ca;q=0.9":          "en-gb",
		"gl":                      "es-es",
		"gl,en-US;q=0.7,en;q=0.3": "en-us",
		"es-ES,es;q=0.9":          "es-es",
		"":                        "en-gb",
	} {
		if got := matched(m, acceptLanguage); got != want {
			t.Errorf("Accept-Language %q: got %s, want %s", acceptLanguage, got, want)
		}
	}
}

func TestProvisionRejectsBadAliases(t *testing.T) {
	for name, aliases := range map[string]map[string]string{
		"target not available":  {"ca": "ja"},
		"source available":      {"es": "fr"},
		"source not a language": {"ca-ES": "es"},
		"target not a language": {"ca": "es-ES"},
	} {
		m := &Locale{AvailableLocales: strings.Split(available, ","), Aliases: aliases}
		if err := provision(m); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestUnmarshalCaddyfile(t *testing.T) {
	var m Locale
	err := m.UnmarshalCaddyfile(caddyfile.NewTestDispenser(`locale en-gb,es-es,fr-fr {
		alias es ca gl eu
		alias fr oc
	}`))
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if got := strings.Join(m.AvailableLocales, ","); got != "en-gb,es-es,fr-fr" {
		t.Errorf("locales: got %s", got)
	}
	want := map[string]string{"ca": "es", "gl": "es", "eu": "es", "oc": "fr"}
	if len(m.Aliases) != len(want) {
		t.Fatalf("aliases: got %v, want %v", m.Aliases, want)
	}
	for from, to := range want {
		if m.Aliases[from] != to {
			t.Errorf("alias %s: got %q, want %q", from, m.Aliases[from], to)
		}
	}

	var plain Locale
	if err := plain.UnmarshalCaddyfile(caddyfile.NewTestDispenser(`locale en-gb,es-es`)); err != nil {
		t.Fatalf("unmarshal without a block: %v", err)
	}
	if len(plain.AvailableLocales) != 2 || len(plain.Aliases) != 0 {
		t.Errorf("without a block: got %v, %v", plain.AvailableLocales, plain.Aliases)
	}
}

func TestUnmarshalCaddyfileRejects(t *testing.T) {
	for name, input := range map[string]string{
		"no locales":           `locale`,
		"two arguments":        `locale en-gb es-es`,
		"alias without source": "locale en-gb,es-es {\n alias es\n}",
		"alias twice":          "locale en-gb,es-es,fr-fr {\n alias es ca\n alias fr ca\n}",
		"unknown subdirective": "locale en-gb,es-es {\n fallback es ca\n}",
	} {
		var m Locale
		if err := m.UnmarshalCaddyfile(caddyfile.NewTestDispenser(input)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestServeHTTPSetsLocalePlaceholder(t *testing.T) {
	m := provisioned(t, available, aliases)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Accept-Language", "ca-ES,ca;q=0.9")
	repl := caddy.NewReplacer()
	r = r.WithContext(context.WithValue(r.Context(), caddy.ReplacerCtxKey, repl))

	called := false
	next := caddyhttp.HandlerFunc(func(http.ResponseWriter, *http.Request) error {
		called = true
		return nil
	})
	if err := m.ServeHTTP(httptest.NewRecorder(), r, next); err != nil {
		t.Fatalf("ServeHTTP: %v", err)
	}

	if !called {
		t.Error("next handler not called")
	}
	if got, _ := repl.GetString("locale"); got != "es-es" {
		t.Errorf("{locale}: got %q, want es-es", got)
	}
}
