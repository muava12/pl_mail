package main

import (
	"context"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/push"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The one wire this ticket adds below the JMAP surface: a change to a mailbox
// wakes the endpoint pass, and the pass POSTs one StateChange to the endpoint the
// row names (#217).
//
// This is the composition, not the delivery: the pass's own retry, backoff and
// retirement rules are proved in internal/push against the same kind of local
// endpoint. What is proved here is that the function the mail surface calls on a
// change is the one that reaches the dispatcher, so a change cannot do half of
// what it is supposed to do.

// wiringSource is the smallest store a delivery pass reads: one subscription for
// one account.
type wiringSource struct {
	subscription store.PushSubscription
	deliveries   []store.PushDelivery
}

func (w *wiringSource) DeliverablePushSubscriptions(ctx context.Context, maxFailures int32) ([]store.PushSubscription, error) {
	return []store.PushSubscription{w.subscription}, nil
}

func (w *wiringSource) AccountsByUser(ctx context.Context, userID int32) ([]store.Account, error) {
	return []store.Account{{ID: 12, Email: "owner@example.com"}}, nil
}

func (w *wiringSource) ObjectState(ctx context.Context, accountID int32, objectType string) (string, error) {
	if objectType == "Email" {
		return "7", nil
	}
	return "0", nil
}

func (w *wiringSource) ConfirmPushDelivery(ctx context.Context, id int32) error { return nil }

func (w *wiringSource) FailPushDelivery(ctx context.Context, id int32) (int32, error) { return 1, nil }

func (w *wiringSource) RetirePushSubscription(ctx context.Context, id, maxFailures int32) (int32, error) {
	return maxFailures, nil
}

func (w *wiringSource) RecordPushDelivery(ctx context.Context, delivery store.PushDelivery) error {
	w.deliveries = append(w.deliveries, delivery)
	return nil
}

func TestOneChangeWakesTheEndpoints(t *testing.T) {
	bodies := make(chan string, 1)
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		select {
		case bodies <- string(body):
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer endpoint.Close()

	pool := x509.NewCertPool()
	pool.AddCert(endpoint.Certificate())

	source := &wiringSource{subscription: store.PushSubscription{
		ID: 1, UserID: 7, DeviceClientID: "pixel",
		Transport: store.PushTransportUnifiedPush,
		URL:       endpoint.URL + "/topic",
		Verified:  true,
		Types:     []string{"Email"},
	}}
	pushes := push.NewDispatcher(source, &push.Guard{
		PermitHosts: []string{"127.0.0.1"},
		RootCAs:     pool,
		Timeout:     5 * time.Second,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go pushes.Run(ctx)

	// The mail surface calls this on a change; it is the same function buildMux
	// hands it.
	pushNotifier(jmapserver.NewHub(), pushes)()

	select {
	case body := <-bodies:
		if len(body) == 0 {
			t.Fatal("the endpoint got an empty body, want a StateChange")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the endpoint got no request after one change")
	}
}
