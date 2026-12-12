package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/irinery/middlewareAuth/internal/auth"
	"github.com/irinery/middlewareAuth/internal/codex"
	"github.com/irinery/middlewareAuth/internal/config"
	"github.com/irinery/middlewareAuth/internal/httpapi"
	"github.com/irinery/middlewareAuth/internal/observability"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	env := config.EnvironMap()
	if err := loadPrivateClientToken(env); err != nil {
		slog.Error("credencial privada herdada invalida")
		os.Exit(1)
	}
	cfg, err := config.LoadConfig(ctx, env)
	if err != nil {
		slog.Error("falha ao carregar config", "error", err)
		os.Exit(1)
	}

	logger := observability.NewLogger(slog.Default())
	httpClient := config.NewHTTPClient(cfg.Codex)
	store := auth.NewFileStore(*cfg)
	refresher := auth.NewRefresher(*cfg, store, httpClient)
	codexTransport := codex.NewTransport(cfg.Codex, httpClient)
	handler, err := httpapi.NewHandler(*cfg, store, refresher, codexTransport, httpClient)
	if err != nil {
		logger.Error(ctx, "falha ao carregar token interno", slog.String("error", err.Error()))
		os.Exit(1)
	}
	server := config.NewHTTPServer(cfg.HTTP, handler)
	var listener net.Listener
	connectedFD, connected := os.LookupEnv("MIDDLEWARE_INHERITED_CONNECTION_FD")
	inheritedFD, inherited := os.LookupEnv("MIDDLEWARE_INHERITED_LISTENER_FD")
	if connected && inherited {
		logger.Error(ctx, "configuracao de transporte conflitante")
		os.Exit(1)
	}
	if connected {
		listener, err = inheritedConnection(connectedFD)
		if err != nil {
			logger.Error(ctx, "conexao herdada invalida")
			os.Exit(1)
		}
	} else if inherited {
		listener, err = inheritedListener(inheritedFD, cfg.HTTP)
		if err != nil {
			logger.Error(ctx, "listener herdado invalido", slog.String("error", err.Error()))
			os.Exit(1)
		}
	}

	go func() {
		logger.Info(ctx, "middleware iniciado", slog.String("addr", server.Addr))
		var err error
		if listener == nil {
			err = server.ListenAndServe()
		} else {
			err = server.Serve(listener)
		}
		if connected && errors.Is(err, net.ErrClosed) {
			stop()
			return
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error(ctx, "servidor HTTP falhou", slog.String("error", err.Error()))
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error(context.Background(), "shutdown HTTP falhou", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info(context.Background(), "middleware encerrado")
}
