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
	"github.com/turfaa/apotek-mcp/internal/approval"
	"github.com/turfaa/apotek-mcp/internal/auth"
	"github.com/turfaa/apotek-mcp/internal/config"
	"github.com/turfaa/apotek-mcp/internal/connection"
	"github.com/turfaa/apotek-mcp/internal/debt"
	"github.com/turfaa/apotek-mcp/internal/drug"
	"github.com/turfaa/apotek-mcp/internal/employee"
	"github.com/turfaa/apotek-mcp/internal/explorer"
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
// scopes and the configuration allow. High-risk tools register their
// actions in approvals.
func Tools(cfg config.Config, approvals *approval.Tools) []mcpserver.Tool {
	v := vmedis.NewClient(cfg.VmedisProxyURL)
	h := hris.NewClient(cfg.HRISProxyURL)
	vw := vmedis.NewWriter(cfg.VmedisProxyURL)
	vx := vmedis.NewExplorer(cfg.VmedisProxyURL)
	hw := hris.NewWriter(cfg.HRISProxyURL)
	return []mcpserver.Tool{
		// Stock and prices.
		drug.SearchDrugs(v),
		drug.GetDrugHistory(v),
		drug.GetStockOpnames(v),
		// Sales and shifts.
		sale.GetSalesStatistics(v),
		sale.GetSoldDrugs(v),
		sale.FindSalesInvoices(v),
		sale.FindSalesReturns(v),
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
		salary.GetLeaveConversions(h),
		// Accounting, live from Vmedis.
		journal.SearchJournals(v, cfg.JournalsNeedPayroll),
		journal.GetJournal(v, cfg.JournalsNeedPayroll),
		// System.
		system.GetSyncStatus(v),
		system.GetVmedisTokens(v),
		approval.StatusTool(approvals.Store),

		// Ordinary writes (step 4, config write_tools).
		procurement.GetPurchaseOrderOptions(v),
		procurement.CreatePurchaseOrder(vw, h, cfg.DashboardURL),
		procurement.RefreshPurchaseOrderItems(vw),
		procurement.RecordRejectedDrug(vw),
		procurement.UpdateRejectedDrug(vw),
		employee.CreateEmployee(hw),
		employee.UpdateEmployee(hw),
		employee.SetAttendance(hw),
		employee.CreateAttendanceType(hw),
		employee.SetAttendanceQuota(hw),
		employee.CreateWorkType(hw),
		employee.CreateWorkLog(hw),
		employee.RecordEDSales(hw),
		employee.ChangeEDSaleRecipient(hw),
		salary.AddSalaryComponent(hw),
		salary.AddSalaryExtraInfo(hw),
		salary.ConvertLeave(hw),
		salary.CreateSalarySnapshot(hw, cfg.DashboardURL),
		system.RunSync(vw),
		system.RefreshVmedisTokens(vw),

		// High-risk actions, after approval (step 5, config approval_tools).
		procurement.CancelPurchaseOrder(approvals, vw, h),
		debt.CreateDebtPaymentFile(approvals, vw),
		debt.SetBankAccount(approvals, vw, hw),
		salary.CreateSalaryTransferFile(approvals, hw),
		salary.PostSalaryJournal(approvals, hw),
		system.DeleteRecord(approvals, vw, hw),

		// Riset Vmedis (config explorer_tools, explorer_write_tools).
		explorer.ExploreVmedis(vx),
		explorer.CallVmedis(vx),
		explorer.RequestVmedisCall(approvals, vx, vw, cfg.VmedisURL),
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

	act := activity.NewDatabase(pool)
	approvalsDB := approval.NewDatabase(pool)
	approvals := approval.NewTools(approvalsDB, cfg.DashboardURL)
	mcp := mcpserver.New(cfg.MCPURL(), conns, act, rc, Tools(cfg, approvals)).
		WithPayroll(cfg.PayrollTools).
		WithWrites(cfg.WriteTools, cfg.ApprovalTools, act).
		WithExplorer(cfg.ExplorerTools, cfg.ExplorerWriteTools)
	// Switched off, nothing can be approved either.
	actions := approvals.Actions
	if !cfg.ApprovalTools {
		actions = approval.Actions{}
	}
	if !cfg.PayrollTools {
		actions = actions.WithoutPayroll()
	}
	if !cfg.ExplorerTools || !cfg.ExplorerWriteTools {
		actions = actions.WithoutExplore()
	}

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
	guard := auth.NewGuard(cfg.InternalSecret, rc)
	approvalRoutes := approval.NewHandler(guard, approvalsDB, actions, act).Routes()
	internal.Handle("/internal/v1/approvals", approvalRoutes)
	internal.Handle("/internal/v1/approvals/", approvalRoutes)
	internal.Handle("/internal/v1/activity", activity.NewHandler(guard, act).Routes())
	internal.Handle("/internal/v1/", connection.NewHandler(guard, cfg.PublicURL, cfg.MCPURL(), conns, as).Routes())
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
		activity.NewDatabase(pool), connection.NewDatabase(pool), oauth.NewDatabase(pool), approval.NewDatabase(pool),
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
