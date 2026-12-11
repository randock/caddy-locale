package locale

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"go.uber.org/zap"
	"golang.org/x/text/language"
)

func init() {
	caddy.RegisterModule(Locale{})
	httpcaddyfile.RegisterHandlerDirective("locale", parseCaddyfile)
}

// Locale implements an HTTP handler that provides locale functionality
type Locale struct {
	// AvailableLocales contains the list of supported locales
	AvailableLocales []string `json:"available_locales,omitempty"`

	// Aliases maps a language that is not available to the available language
	// its speakers read: a regional language to the language of its country
	// (ca -> es, fy -> nl). An aliased language counts as that language, at
	// its own place in the visitor's preferences.
	//
	// The matcher has fallbacks of its own for some of them (gl -> es), but
	// those only win when nothing else in the header is available, and
	// browsers in a regional language append English by default (Firefox
	// sends `gl,en-US;q=0.7,en;q=0.3`), so those visitors got English.
	Aliases map[string]string `json:"aliases,omitempty"`

	// Matcher is used to match the best available language
	matcher language.Matcher

	// aliases is Aliases, parsed
	aliases map[language.Base]language.Tag

	logger *zap.Logger
}

// CaddyModule returns the Caddy module information.
func (Locale) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.handlers.locale",
		New: func() caddy.Module { return new(Locale) },
	}
}

// Provision sets up the module.
func (m *Locale) Provision(ctx caddy.Context) error {
	m.logger = ctx.Logger(m)

	// Convert available locales to language tags
	var tags []language.Tag
	available := make(map[language.Base]bool)
	for _, loc := range m.AvailableLocales {
		// Try to parse as a simple language code first
		tag := language.Make(loc)
		if tag == language.Und {
			// If that fails, try parsing as a full language tag
			var err error
			tag, err = language.Parse(loc)
			if err != nil {
				return fmt.Errorf("invalid locale %q: %v", loc, err)
			}
		}
		// Create a clean tag for consistency
		cleanTag := makeCleanTag(tag)
		tags = append(tags, cleanTag)

		base, _ := cleanTag.Base()
		available[base] = true
	}

	m.aliases = make(map[language.Base]language.Tag, len(m.Aliases))
	for from, to := range m.Aliases {
		fromBase, err := language.ParseBase(from)
		if err != nil {
			return fmt.Errorf("invalid alias language %q: %v", from, err)
		}
		toBase, err := language.ParseBase(to)
		if err != nil {
			return fmt.Errorf("invalid alias language %q: %v", to, err)
		}
		if available[fromBase] {
			return fmt.Errorf("alias %q -> %q: %q is an available locale", from, to, from)
		}
		if !available[toBase] {
			return fmt.Errorf("alias %q -> %q: %q is not an available locale", from, to, to)
		}

		toTag, err := language.Compose(toBase)
		if err != nil {
			return fmt.Errorf("invalid alias language %q: %v", to, err)
		}
		m.aliases[fromBase] = toTag
	}

	// Create a matcher for the available languages
	m.matcher = language.NewMatcher(tags)

	// Log the available tags
	m.logger.Debug("available locales",
		zap.Strings("input", m.AvailableLocales),
		zap.Strings("tags", func() []string {
			result := make([]string, len(tags))
			for i, tag := range tags {
				result[i] = tag.String()
			}
			return result
		}()))

	return nil
}

// Validate implements caddy.Validator.
func (m *Locale) Validate() error {
	if len(m.AvailableLocales) == 0 {
		return fmt.Errorf("no available locales specified")
	}
	return nil
}

// makeCleanTag creates a clean language tag from the given tag, preserving script and region when present
func makeCleanTag(tag language.Tag) language.Tag {
	// Get the language components
	base, _ := tag.Base()
	script, scriptConf := tag.Script()
	region, regionConf := tag.Region()

	// Create a clean language tag
	if scriptConf == language.Exact && regionConf == language.Exact {
		// If we have both script and region, use them
		return language.Make(base.String() + "-" + script.String() + "-" + region.String())
	} else if scriptConf == language.Exact {
		// If we only have script, use it
		return language.Make(base.String() + "-" + script.String())
	} else if regionConf == language.Exact {
		// If we only have region, use it
		return language.Make(base.String() + "-" + region.String())
	}
	// Otherwise just use the base language
	return language.Make(base.String())
}

// match returns the available locale that best fits an Accept-Language header:
// language.MatchStrings, with the aliased languages replaced first.
func (m Locale) match(acceptLang string) language.Tag {
	desired, _, err := language.ParseAcceptLanguage(acceptLang)
	if err == nil {
		for i, tag := range desired {
			base, _ := tag.Base()
			if alias, ok := m.aliases[base]; ok {
				desired[i] = alias
			}
		}

		if tag, _, confidence := m.matcher.Match(desired...); confidence != language.No {
			return tag
		}
	}

	// Nothing in the header is available: the first locale is the default.
	tag, _, _ := m.matcher.Match()
	return tag
}

// ServeHTTP implements caddyhttp.MiddlewareHandler.
func (m Locale) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	// Get Accept-Language header
	acceptLang := r.Header.Get("Accept-Language")

	// Create a clean language tag
	cleanTag := makeCleanTag(m.match(acceptLang))

	// Log the language matching details
	m.logger.Debug("language matching",
		zap.String("accept_language", acceptLang),
		zap.String("best_match", cleanTag.String()))

	// Store the selected locale, in lowercase, on the replacer the request
	// already carries. Installing a fresh replacer here would drop every
	// placeholder Caddy has populated ({query}, {uri}, {host}, ...) for all
	// handlers ordered after this one, leaving `{locale}` as the only usable
	// placeholder in — for example — a `redir` target.
	repl := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer)
	locale := strings.ToLower(cleanTag.String())
	repl.Set("locale", locale)

	// Log the final locale being used
	m.logger.Debug("selected locale",
		zap.String("locale", locale))

	return next.ServeHTTP(w, r)
}

// UnmarshalCaddyfile implements caddyfile.Unmarshaler. Syntax:
//
//	locale <locales> {
//		alias <available language> <languages...>
//	}
func (m *Locale) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	for d.Next() {
		// Parse available_locales argument
		if !d.NextArg() {
			return d.ArgErr()
		}

		// Split the locales by comma
		locales := strings.Split(d.Val(), ",")
		for i := range locales {
			locales[i] = strings.TrimSpace(locales[i])
		}
		m.AvailableLocales = locales

		if d.NextArg() {
			return d.ArgErr()
		}

		for nesting := d.Nesting(); d.NextBlock(nesting); {
			switch d.Val() {
			case "alias":
				args := d.RemainingArgs()
				if len(args) < 2 {
					return d.ArgErr()
				}
				if m.Aliases == nil {
					m.Aliases = make(map[string]string)
				}
				for _, from := range args[1:] {
					if _, ok := m.Aliases[from]; ok {
						return d.Errf("language %q is aliased twice", from)
					}
					m.Aliases[from] = args[0]
				}
			default:
				return d.Errf("unrecognized subdirective %q", d.Val())
			}
		}
	}
	return nil
}

// parseCaddyfile unmarshals tokens from h into a new Middleware.
func parseCaddyfile(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	var m Locale
	err := m.UnmarshalCaddyfile(h.Dispenser)
	return m, err
}

// Interface guards
var (
	_ caddy.Provisioner           = (*Locale)(nil)
	_ caddy.Validator             = (*Locale)(nil)
	_ caddyhttp.MiddlewareHandler = (*Locale)(nil)
	_ caddyfile.Unmarshaler       = (*Locale)(nil)
)
