// Package server wires the two listeners: the public one (MCP, OAuth,
// metadata, health), reached through the tunnel, and the internal one for
// the dashboard, reachable only inside the cluster.
package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"golang.org/x/sync/errgroup"

	"github.com/turfaa/apotek-mcp/internal/activity"
	"github.com/turfaa/apotek-mcp/internal/auth"
	"github.com/turfaa/apotek-mcp/internal/config"
	"github.com/turfaa/apotek-mcp/internal/connection"
	"github.com/turfaa/apotek-mcp/internal/debt"
	"github.com/turfaa/apotek-mcp/internal/drug"
	"github.com/turfaa/apotek-mcp/internal/employee"
	"github.com/turfaa/apotek-mcp/internal/hris"
	"github.com/turfaa/apotek-mcp/internal/journal"
	"github.com/turfaa/apotek-mcp/internal/mcpserver"
	"github.com/turfaa/apotek-mcp/internal/oauth"
	"github.com/turfaa/apotek-mcp/internal/procurement"
	"github.com/turfaa/apotek-mcp/internal/salary"
	"github.com/turfaa/apotek-mcp/internal/sale"
	"github.com/turfaa/apotek-mcp/internal/system"
	"github.com/turfaa/apotek-mcp/internal/vmedis"
)

// Tools are every tool the server offers. A connection sees only those its
// scopes allow.
func Tools(cfg config.Config) []mcpserver.Tool {
	v := vmedis.NewClient(cfg.VmedisProxyURL)
	h := hris.NewClient(cfg.HRISProxyURL)
	return []mcpserver.Tool{
		// Stock and prices.
		drug.SearchDrugs(v),
		drug.GetDrugHistory(v),
		drug.GetStockOpnames(v),
		// Sales and shifts.
		sale.GetSalesStatistics(v),
		sale.GetSoldDrugs(v),
		sale.FindSalesInvoices(v),
		sale.GetShifts(v),
		// Purchasing.
		procurement.GetReorderRecommendations(v),
		procurement.FindPurchaseOrders(v, cfg.DashboardURL),
		procurement.FindPurchaseInvoices(v),
		procurement.GetSuppliers(v),
		procurement.GetInvoiceCalculators(v),
		procurement.FindRejectedDrugs(v),
		// Debts and bank.
		debt.GetSupplierDebts(v),
		debt.GetPaymentFiles(v),
		debt.GetBankAccounts(v, h),
		// Employees.
		employee.GetEmployees(h),
		employee.GetAttendance(h),
		employee.GetWorkLogs(h),
		employee.GetEDSales(h),
		// Salary.
		salary.GetSalary(h),
		salary.GetSalarySnapshots(h, cfg.DashboardURL),
		// Accounting, live from Vmedis.
		journal.SearchJournals(v, cfg.JournalsNeedPayroll),
		journal.GetJournal(v, cfg.JournalsNeedPayroll),
		// System.
		system.GetSyncStatus(v),
		system.GetVmedisTokens(v),
	}
}

// resourceMetadataPath is the protected resource metadata of /mcp (RFC 9728:
// the well-known prefix followed by the resource's path).
const resourceMetadataPath = "/.well-known/oauth-protected-resource/mcp"

type Handlers struct {
	Public   http.Handler
	Internal http.Handler
}

// New builds both handlers. transport fetches client metadata documents
// (nil: the default).
func New(cfg config.Config, pool *pgxpool.Pool, rc auth.Checker, transport http.RoundTripper) (Handlers, error) {
	conns := connection.NewDatabase(pool)
	as, err := oauth.New(oauth.Config{
		Issuer:     cfg.PublicURL,
		Resource:   cfg.MCPURL(),
		ConnectURL: cfg.DashboardURL + "/assistant/connect",
		Transport:  transport,
	}, conns, oauth.NewDatabase(pool))
	if err != nil {
		return Handlers{}, err
	}

	mcp := mcpserver.New(cfg.MCPURL(), conns, activity.NewDatabase(pool), rc, Tools(cfg)).WithPayroll(cfg.PayrollTools)

	health := healthHandler(pool)

	public := http.NewServeMux()
	public.Handle("/mcp", mcp.Handler(cfg.PublicURL+resourceMetadataPath))
	prm := mcpauth.ProtectedResourceMetadataHandler(mcpserver.ResourceMetadata(cfg.MCPURL(), cfg.PublicURL))
	public.Handle("GET "+resourceMetadataPath, prm)
	public.Handle("GET /.well-known/oauth-protected-resource", prm)
	public.Handle("/.well-known/oauth-authorization-server", as.Handler())
	public.Handle("/authorize", as.Handler())
	public.Handle("/authorize/", as.Handler())
	public.Handle("/token", as.Handler())
	public.Handle("GET /health", health)
	for _, name := range []string{"favicon.ico", "icon-192x192.png", "icon-512x512.png"} {
		public.Handle("GET /"+name, iconHandler(name))
	}
	public.HandleFunc("/", http.NotFound)

	internal := http.NewServeMux()
	internal.Handle("/internal/v1/", connection.NewHandler(auth.NewGuard(cfg.InternalSecret, rc), cfg.PublicURL, cfg.MCPURL(), conns, as).Routes())
	internal.Handle("GET /health", health)
	internal.HandleFunc("/", http.NotFound)

	return Handlers{
		Public:   otelhttp.NewHandler(securityHeaders(limitBody(public)), "public", otelhttp.WithSpanNameFormatter(spanName)),
		Internal: otelhttp.NewHandler(securityHeaders(limitBody(internal)), "internal", otelhttp.WithSpanNameFormatter(spanName)),
	}, nil
}

func spanName(_ string, r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	return r.Method
}

// securityHeaders: nothing here is meant to be framed, sniffed or cached
// by shared caches.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next.ServeHTTP(w, r)
	})
}

func healthHandler(pool *pgxpool.Pool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(ctx); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
}

// Run serves both listeners until ctx ends, then shuts them down, and purges
// old data every hour meanwhile.
func Run(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, h Handlers) error {
	public := &http.Server{Addr: cfg.PublicAddr, Handler: h.Public, MaxHeaderBytes: 16 << 10, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	internal := &http.Server{Addr: cfg.InternalAddr, Handler: h.Internal, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}

	purgers := []interface{ Purge(context.Context) error }{
		activity.NewDatabase(pool), connection.NewDatabase(pool), oauth.NewDatabase(pool),
	}

	g, ctx := errgroup.WithContext(ctx)
	for _, s := range []*http.Server{public, internal} {
		g.Go(func() error {
			slog.Info("Listening", "addr", s.Addr)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		})
	}
	g.Go(func() error {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return errors.Join(public.Shutdown(shutdownCtx), internal.Shutdown(shutdownCtx))
	})
	g.Go(func() error {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			for _, d := range purgers {
				if err := d.Purge(ctx); err != nil && ctx.Err() == nil {
					slog.Error("Purging old data", "error", err)
				}
			}
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
			}
		}
	})
	return g.Wait()
}
