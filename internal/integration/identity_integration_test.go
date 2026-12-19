//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/crypto"
	httpadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/http"
	natsadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/nats"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	identityv1 "github.com/rojoherrero/rivendell-forge-identity/internal/gen/proto/forge/identity/v1"
	"google.golang.org/protobuf/proto"
)

func envOr(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}

func TestIdentityEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Fatal("DATABASE_URL environment variable is required for integration tests (run via make test-integration)")
	}
	natsURL := envOr("NATS_URL", "nats://localhost:4222")

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := postgres.RunMigrations(ctx, pool); err != nil {
		t.Fatalf("run migrations: %v", err)
	}

	// Clean tables for deterministic test run (and clean up afterward so local dev DB stays fresh)
	if _, err := pool.Exec(ctx, "TRUNCATE TABLE outbox_events, refresh_tokens, identity_roles, identities RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_, _ = pool.Exec(cleanCtx, "TRUNCATE TABLE outbox_events, refresh_tokens, identity_roles, identities RESTART IDENTITY CASCADE")
	})

	nc, err := natsgo.Connect(natsURL)
	if err != nil {
		t.Fatalf("connect nats: %v", err)
	}
	defer nc.Close()

	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("jetstream new: %v", err)
	}

	publisher, err := natsadapter.NewPublisher(ctx, nc)
	if err != nil {
		t.Fatalf("init publisher: %v", err)
	}

	stream, err := js.Stream(ctx, natsadapter.StreamName)
	if err != nil {
		t.Fatalf("get stream: %v", err)
	}
	if err := stream.Purge(ctx); err != nil {
		t.Fatalf("purge stream: %v", err)
	}

	privKey, err := crypto.GenerateEd25519PrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := crypto.NewEd25519TokenIssuer("it-key-1", privKey, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	hasher := crypto.NewArgon2idHasher()

	outboxNotify := make(chan struct{}, 1)
	uow := postgres.NewUnitOfWork(pool, postgres.WithOutboxNotify(outboxNotify))
	idRepo := postgres.NewIdentityRepo(pool)
	tokRepo := postgres.NewRefreshTokenRepo(pool)

	authSvc := app.NewAuthService(uow, idRepo, tokRepo, hasher, issuer, app.SystemClock{}, 7*24*time.Hour)
	idSvc := app.NewIdentityService(uow, idRepo, hasher, app.SystemClock{})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	relayCtx, cancelRelay := context.WithCancel(ctx)
	relayDone := make(chan struct{})
	relay := postgres.NewOutboxRelay(pool, publisher, logger, postgres.WithNotifyChannel(outboxNotify))
	go func() {
		defer close(relayDone)
		relay.Run(relayCtx)
	}()
	t.Cleanup(func() {
		cancelRelay()
		<-relayDone
	})

	created, err := idSvc.BootstrapSteward(ctx, "elrond@rivendell.elf", "Elrond", "elrond-steward-pass-123")
	if err != nil || !created {
		t.Fatalf("bootstrap steward: created=%v err=%v", created, err)
	}

	srv := httptest.NewServer(httpadapter.NewServer(authSvc, idSvc, func(ctx context.Context) error {
		return pool.Ping(ctx)
	}, logger).Handler())
	defer srv.Close()

	client := srv.Client()

	// 1. Login as steward
	loginResp := doJSON(t, client, http.MethodPost, srv.URL+"/v1/auth/login", "", map[string]any{
		"email":    "elrond@rivendell.elf",
		"password": "elrond-steward-pass-123",
	}, http.StatusOK)

	accessToken := loginResp["access_token"].(string)
	refreshToken1 := loginResp["refresh_token"].(string)

	// 2. Verify JWKS independently validates the Access JWT
	jwksResp := doJSON(t, client, http.MethodGet, srv.URL+"/.well-known/jwks.json", "", nil, http.StatusOK)
	keys := jwksResp["keys"].([]any)
	firstKey := keys[0].(map[string]any)
	pubBytes, err := base64.RawURLEncoding.DecodeString(firstKey["x"].(string))
	if err != nil {
		t.Fatal(err)
	}
	parsedJWT, err := jwt.Parse(accessToken, func(tok *jwt.Token) (any, error) {
		return ed25519.PublicKey(pubBytes), nil
	})
	if err != nil || !parsedJWT.Valid {
		t.Fatalf("JWKS verification failed: %v", err)
	}

	// 3. Refresh token rotation & replay family revocation
	refreshResp := doJSON(t, client, http.MethodPost, srv.URL+"/v1/auth/refresh", "", map[string]any{
		"refresh_token": refreshToken1,
	}, http.StatusOK)
	refreshToken2 := refreshResp["refresh_token"].(string)

	// Replaying token 1 must fail with 401 and revoke token 2
	doJSON(t, client, http.MethodPost, srv.URL+"/v1/auth/refresh", "", map[string]any{
		"refresh_token": refreshToken1,
	}, http.StatusUnauthorized)
	doJSON(t, client, http.MethodPost, srv.URL+"/v1/auth/refresh", "", map[string]any{
		"refresh_token": refreshToken2,
	}, http.StatusUnauthorized)

	// 4. Create a smith, promote to master_smith, then deactivate
	smithResp := doJSON(t, client, http.MethodPost, srv.URL+"/v1/identities", accessToken, map[string]any{
		"email":        "celebrimbor@rivendell.elf",
		"display_name": "Celebrimbor",
		"password":     "forging-rings-secret-123",
		"roles":        []string{"smith"},
	}, http.StatusCreated)
	smithID := smithResp["id"].(string)

	doJSON(t, client, http.MethodPut, srv.URL+"/v1/identities/"+smithID+"/roles", accessToken, map[string]any{
		"roles": []string{"master_smith"},
	}, http.StatusOK)

	// 4b. Steward lists identities with role filter
	listResp := doJSON(t, client, http.MethodGet, srv.URL+"/v1/identities?role=master_smith&status=active", accessToken, nil, http.StatusOK)
	if total := int(listResp["total"].(float64)); total != 1 {
		t.Fatalf("expected total=1 active master_smith, got %d", total)
	}
	listedItems := listResp["items"].([]any)
	if len(listedItems) != 1 || listedItems[0].(map[string]any)["id"].(string) != smithID {
		t.Fatalf("unexpected listed items: %+v", listedItems)
	}

	doJSON(t, client, http.MethodPost, srv.URL+"/v1/identities/"+smithID+"/deactivate", accessToken, map[string]any{
		"reason": "retired from the forge",
	}, http.StatusOK)

	// 5. Verify all 4 Protobuf events exist on NATS JetStream (bootstrap created + smith created + roles updated + deactivated)
	cons, err := stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		DeliverPolicy: jetstream.DeliverAllPolicy,
		AckPolicy:     jetstream.AckExplicitPolicy,
	})
	if err != nil {
		t.Fatalf("create consumer: %v", err)
	}
	batch, err := cons.Fetch(4, jetstream.FetchMaxWait(5*time.Second))
	if err != nil {
		t.Fatalf("fetch events: %v", err)
	}

	var subjects []string
	for msg := range batch.Messages() {
		subjects = append(subjects, msg.Subject())
		switch msg.Subject() {
		case natsadapter.SubjectIdentityCreated:
			var evt identityv1.IdentityCreated
			if err := proto.Unmarshal(msg.Data(), &evt); err != nil {
				t.Fatalf("unmarshal IdentityCreated: %v", err)
			}
			if evt.GetMetadata().GetEventId() == "" || evt.GetIdentityId() == "" {
				t.Fatalf("incomplete IdentityCreated: %+v", &evt)
			}
		case natsadapter.SubjectIdentityRolesUpdate:
			var evt identityv1.IdentityRolesUpdated
			if err := proto.Unmarshal(msg.Data(), &evt); err != nil {
				t.Fatalf("unmarshal IdentityRolesUpdated: %v", err)
			}
			if evt.GetIdentityId() != smithID {
				t.Fatalf("expected smithID %s, got %s", smithID, evt.GetIdentityId())
			}
		case natsadapter.SubjectIdentityDeactivated:
			var evt identityv1.IdentityDeactivated
			if err := proto.Unmarshal(msg.Data(), &evt); err != nil {
				t.Fatalf("unmarshal IdentityDeactivated: %v", err)
			}
			if evt.GetIdentityId() != smithID || evt.GetReason() != "retired from the forge" {
				t.Fatalf("unexpected IdentityDeactivated: %+v", &evt)
			}
		}
		_ = msg.Ack()
	}

	if len(subjects) != 4 {
		t.Fatalf("expected 4 JetStream events, got %d: %v", len(subjects), subjects)
	}

	// 6. Verify all 4 outbox_events rows were persisted and marked published_at IS NOT NULL.
	// Poll briefly because the 4th JetStream message can arrive before the relay's Postgres tx commits.
	var totalOutbox, unpublishedOutbox int
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := pool.QueryRow(ctx, "SELECT COUNT(*), COUNT(*) FILTER (WHERE published_at IS NULL) FROM outbox_events").Scan(&totalOutbox, &unpublishedOutbox); err != nil {
			t.Fatalf("query outbox_events: %v", err)
		}
		if totalOutbox == 4 && unpublishedOutbox == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected 4 published outbox_events (0 unpublished), got total=%d unpublished=%d", totalOutbox, unpublishedOutbox)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func doJSON(t *testing.T, client *http.Client, method, url, bearer string, body any, wantStatus int) map[string]any {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s: expected status %d, got %d (body: %s)", method, url, wantStatus, resp.StatusCode, string(respBytes))
	}
	if len(respBytes) == 0 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(respBytes, &out); err != nil {
		t.Fatalf("decode response JSON (%s): %v", string(respBytes), err)
	}
	return out
}
