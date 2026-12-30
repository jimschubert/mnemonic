package main

import (
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jimschubert/mnemonic/internal/config"
	"github.com/jimschubert/mnemonic/internal/controller"
	"github.com/jimschubert/mnemonic/internal/daemon"
	"github.com/jimschubert/mnemonic/internal/logging"
	"github.com/jimschubert/mnemonic/internal/store"
	"github.com/jimschubert/mnemonic/internal/store/sqlitestore"
	"github.com/jimschubert/mnemonic/internal/store/yamlstore"
)

type journalBackend interface {
	History(id string, limit int) ([]store.Revision, error)
	Undo(opID string, force bool) (*store.Op, error)
	PurgeHistory() (store.PurgeResult, error)
	Close() error
}

// journalFlags are the options needed to open the store when the daemon isn't running.
type journalFlags struct {
	scopeFlags
	Embedding embeddable `embed:"" prefix:"embedding-"`
	Store     storeFlags `embed:"" prefix:"store-"`
}

// open uses the daemon when it's running, otherwise the local store.
func (f *journalFlags) open(conf config.Config) (journalBackend, error) {
	f.Embedding.applyConfig(&conf)
	f.Store.applyConfig(&conf)

	if daemon.IsRunning(conf) {
		client := newDaemonAdminClient(conf)
		// undoing a compact run embeds every entry again
		client.timeout = max(client.timeout, 2*time.Minute)
		return daemonJournalBackend{client: client}, nil
	}

	// logs default to stdout, which would break --json
	logger := logging.NewWithWriter(slog.LevelWarn, os.Stderr)
	scopes := f.createScopes()
	var st store.Store
	var err error
	switch conf.Store.Type {
	case "sqlite":
		st, err = sqlitestore.New(conf.SQLiteStorePath(),
			logger,
			sqlitestore.WithConfiguredScopes(slices.Collect(maps.Keys(scopes))),
			sqlitestore.WithAutoHitCounting(false),
		)
	default:
		st, err = yamlstore.New(scopes, logger, yamlstore.WithAutoHitCounting(false))
	}
	if err != nil {
		return nil, fmt.Errorf("opening store: %w", err)
	}
	return controller.New(conf,
		controller.WithStore(st),
		controller.WithLogger(logger),
		controller.WithSkipInitialSync(true),
		controller.WithMnemonicDir(f.GlobalDir),
	)
}

type daemonJournalBackend struct {
	client *daemonAdminClient
}

func (b daemonJournalBackend) History(id string, limit int) ([]store.Revision, error) {
	var res struct {
		Revisions []store.Revision `json:"revisions"`
	}
	q := url.Values{"id": {id}, "limit": {strconv.Itoa(limit)}}
	u := url.URL{Scheme: "http", Host: "unix", Path: "/api/admin/history", RawQuery: q.Encode()}
	if err := b.send(http.MethodGet, u.String(), nil, &res); err != nil {
		return nil, err
	}
	return res.Revisions, nil
}

func (b daemonJournalBackend) Undo(opID string, force bool) (*store.Op, error) {
	var op store.Op
	if err := b.send(http.MethodPost, "/api/admin/undo", map[string]any{"op_id": opID, "force": force}, &op); err != nil {
		return nil, err
	}
	return &op, nil
}

func (b daemonJournalBackend) PurgeHistory() (store.PurgeResult, error) {
	var result store.PurgeResult
	err := b.send(http.MethodDelete, "/api/admin/history", nil, &result)
	return result, err
}

func (b daemonJournalBackend) Close() error {
	return nil
}

func (b daemonJournalBackend) send(method, path string, body any, out any) error {
	err := b.client.doJSON(method, path, body, out)
	// this is the mux's own response, so the route doesn't exist
	if err != nil && strings.Contains(err.Error(), "404 page not found") {
		return fmt.Errorf("the running daemon is too old to support history; restart it with 'mnemonic stop'")
	}
	return err
}
