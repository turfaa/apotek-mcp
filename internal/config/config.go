// Package config loads the service's configuration: YAML files given with
// --config (later files override earlier ones, e.g. config.yaml then
// secret.yaml), then APOTEK_MCP_* environment variables, e.g.
// APOTEK_MCP_INTERNAL_SECRET for internal_secret.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/viper"
)

type Config struct {
	// PublicURL is the address assistants reach this service at, e.g.
	// https://mcp.auliafarma.co.id. It is the OAuth issuer, and the MCP
	// endpoint (the protected resource) is PublicURL + "/mcp".
	PublicURL string `mapstructure:"public_url"`
	// DashboardURL is the dashboard's address, e.g. https://auliafarma.co.id.
	// Sign-in sends the browser to its connect page.
	DashboardURL string `mapstructure:"dashboard_url"`

	// PublicAddr serves /mcp, OAuth, /.well-known and /health. Exposed
	// through the tunnel.
	PublicAddr string `mapstructure:"public_addr"`
	// InternalAddr serves /internal/v1 to the dashboard, inside the cluster
	// only, and /health.
	InternalAddr string `mapstructure:"internal_addr"`

	// DatabaseURL is a Postgres connection string (secret).
	DatabaseURL string `mapstructure:"database_url"`
	// InternalSecret must be sent by the dashboard in X-Internal-Secret on
	// every /internal/v1 request (secret). At least 32 characters.
	InternalSecret string `mapstructure:"internal_secret"`

	// VmedisProxyURL is vmedis-proxy-api's /api base, e.g.
	// http://backend-server.vmedis/api. Roles and drugs come from it.
	VmedisProxyURL string `mapstructure:"vmedis_proxy_url"`
	// HRISProxyURL is apotek-hris's /api base, e.g.
	// http://backend-server.apotek-hris/api. Employees, attendance and
	// salaries come from it.
	HRISProxyURL string `mapstructure:"hris_proxy_url"`

	// PayrollTools switches on salary, journal and bank data (FR-23): the
	// payroll tools, and those fields in other tools, for connections with
	// apotek.payroll. Off by default; off, the connect page still offers the
	// permission, so nobody has to reconnect when it's switched on.
	PayrollTools bool `mapstructure:"payroll_tools"`
	// JournalsNeedPayroll makes search_journals and get_journal need
	// apotek.payroll, because entries for posted salaries carry the amounts.
	// On by default. Off, every read connection can search journals, but
	// still only while PayrollTools is on.
	JournalsNeedPayroll bool `mapstructure:"journals_need_payroll"`
	// WriteTools switches on the ordinary write tools (step 4). Off, no
	// connection sees them, whatever its scopes: the rollback for writes.
	WriteTools bool `mapstructure:"write_tools"`
	// ApprovalTools switches on the high-risk tools that wait for an
	// admin's approval in the dashboard (step 5).
	ApprovalTools bool `mapstructure:"approval_tools"`
}

// MCPURL is the MCP endpoint, which is also the OAuth resource identifier.
func (c Config) MCPURL() string { return c.PublicURL + "/mcp" }

func Load(files []string) (Config, error) {
	v := viper.New()
	v.SetDefault("public_addr", ":8080")
	v.SetDefault("internal_addr", ":8081")
	v.SetDefault("vmedis_proxy_url", "http://backend-server.vmedis/api")
	v.SetDefault("hris_proxy_url", "http://backend-server.apotek-hris/api")
	v.SetDefault("payroll_tools", false)
	v.SetDefault("journals_need_payroll", true)
	v.SetDefault("write_tools", false)
	v.SetDefault("approval_tools", false)

	v.SetEnvPrefix("APOTEK_MCP")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	for _, key := range []string{"public_url", "dashboard_url", "database_url", "internal_secret"} {
		_ = v.BindEnv(key)
	}

	for i, f := range files {
		v.SetConfigFile(f)
		var err error
		if i == 0 {
			err = v.ReadInConfig()
		} else {
			err = v.MergeInConfig()
		}
		if err != nil {
			return Config{}, fmt.Errorf("read config %s: %w", f, err)
		}
	}

	var c Config
	if err := v.Unmarshal(&c); err != nil {
		return Config{}, fmt.Errorf("unmarshal config: %w", err)
	}

	c.PublicURL = strings.TrimRight(c.PublicURL, "/")
	c.DashboardURL = strings.TrimRight(c.DashboardURL, "/")
	c.VmedisProxyURL = strings.TrimRight(c.VmedisProxyURL, "/")
	c.HRISProxyURL = strings.TrimRight(c.HRISProxyURL, "/")
	return c, nil
}

// ValidateServe checks what `serve` needs.
func (c Config) ValidateServe() error {
	var errs []error
	for name, u := range map[string]string{"public_url": c.PublicURL, "dashboard_url": c.DashboardURL} {
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" {
			errs = append(errs, fmt.Errorf("%s must be an origin such as https://example.com, got %q", name, u))
			continue
		}
		if parsed.Scheme != "https" && parsed.Hostname() != "localhost" && parsed.Hostname() != "127.0.0.1" {
			errs = append(errs, fmt.Errorf("%s must use https", name))
		}
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("database_url is required"))
	}
	if len(c.InternalSecret) < 32 {
		errs = append(errs, errors.New("internal_secret must be at least 32 characters"))
	}
	if c.VmedisProxyURL == "" {
		errs = append(errs, errors.New("vmedis_proxy_url is required"))
	}
	if c.HRISProxyURL == "" {
		errs = append(errs, errors.New("hris_proxy_url is required"))
	}
	return errors.Join(errs...)
}
