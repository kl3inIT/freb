package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const liveWait = 15 * time.Second

// checkLiveSocket has a customer follow an order on GET /live through the
// whole middleware chain, with a ticket minted by the API, and hear the seller
// mark it ready. Only the holder of a ticket may follow.
func checkLiveSocket(t *testing.T, svc service) {
	t.Helper()

	owner := bearer(signIn(t, svc, "live.owner@example.com").Token)
	offerID := postedOffer(t, svc, owner)
	customer := bearer(signIn(t, svc, "live.customer@example.com").Token)
	stranger := bearer(signIn(t, svc, "live.stranger@example.com").Token)

	placing := customer.Clone()
	placing.Set("Idempotency-Key", "live-1-0123456789")

	var placed orderResponse

	send(t, http.MethodPost, svc.base+"/orders", placing, cartOf(cartLine{offerID, 1})).decode(t, http.StatusCreated, &placed)

	ticketURL := svc.base + "/orders/" + placed.ID + "/live-ticket"

	if p := send(t, http.MethodPost, ticketURL, stranger, nil).problem(t, http.StatusNotFound); p.Code != "ORDER_NOT_FOUND" {
		t.Errorf("a stranger's ticket: %q", p.Code)
	}

	var ticket struct {
		Ticket string `json:"ticket"`
	}

	send(t, http.MethodPost, ticketURL, customer, nil).decode(t, http.StatusOK, &ticket)

	ctx, cancel := context.WithTimeout(t.Context(), liveWait)
	defer cancel()

	conn, _, err := websocket.Dial( //nolint:bodyclose // the library owns the upgrade response
		ctx, "ws"+strings.TrimPrefix(svc.base, "http")+"/live", nil)
	if err != nil {
		t.Fatalf("opening the socket: %v", err)
	}

	defer func() { _ = conn.CloseNow() }()

	subscribe, err := json.Marshal(map[string]string{"type": "subscribe", "ticket": ticket.Ticket})
	if err != nil {
		t.Fatal(err)
	}

	if err := conn.Write(ctx, websocket.MessageText, subscribe); err != nil {
		t.Fatal(err)
	}

	next := framesAfterPlacing(ctx, t, conn, placed.ID)

	if got := next(); got["type"] != "subscribed" || got["topic"] != "order:"+placed.ID {
		t.Fatalf("subscribing answered %v", got)
	}

	send(t, http.MethodPost, svc.base+"/orders/"+placed.ID+"/ready", owner, nil).decode(t, http.StatusOK, &orderResponse{})

	if got := next(); got["type"] != "order" || got["orderId"] != placed.ID || got["status"] != "ready" {
		t.Errorf("the notice of the order turning ready: %v", got)
	}
}

// framesAfterPlacing reads conn's frames one by one. The notice of the placing
// is delivered after its POST answers, so it may still reach the socket, before
// or after the subscribed frame: it is passed over, once in all.
func framesAfterPlacing(ctx context.Context, t *testing.T, conn *websocket.Conn, orderID string) func() map[string]any {
	t.Helper()

	placingHeard := false

	return func() map[string]any {
		t.Helper()

		frame := nextFrame(ctx, t, conn)
		if !placingHeard && frame["type"] == "order" && frame["orderId"] == orderID && frame["status"] == "confirmed" {
			placingHeard = true

			return nextFrame(ctx, t, conn)
		}

		return frame
	}
}

// nextFrame reads the next frame as an object.
func nextFrame(ctx context.Context, t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()

	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("reading a frame: %v", err)
	}

	var frame map[string]any
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("frame %q is not an object: %v", data, err)
	}

	return frame
}
