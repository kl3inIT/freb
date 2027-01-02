package order_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kl3inIT/second-bite/server/internal/offer"
	"github.com/kl3inIT/second-bite/server/internal/order"
	"github.com/kl3inIT/second-bite/server/internal/platform"
)

const (
	lockOrderRow     = `SELECT 1 FROM order_orders WHERE id = $1 FOR UPDATE`
	lockOfferRow     = `SELECT 1 FROM offer_offers WHERE id = $1 FOR UPDATE`
	lockPromotionRow = `SELECT 1 FROM order_promotions WHERE id = $1 FOR UPDATE`
)

// lineup makes a race happen every time: it holds one row, the calls that
// join stop at it one behind the other, and release lets them all go.
type lineup struct {
	pool   *pgxpool.Pool
	holder pgx.Tx
	calls  []chan error
}

// withOwnPool gives a check connections no other check running beside it can
// hold while its own calls wait for a row.
func (f fixture) withOwnPool(t *testing.T) fixture {
	t.Helper()

	cfg := f.pool.Config().Copy()
	cfg.MaxConns = 8

	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	return newFixture(t, pool)
}

func (f fixture) hold(t *testing.T, lock string, id uuid.UUID) *lineup {
	t.Helper()

	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) })

	if tag, err := tx.Exec(t.Context(), lock, id); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("holding the row: %v, %v", tag, err)
	}

	return &lineup{pool: f.pool, holder: tx}
}

// join sends call and returns once it waits for the row held, directly or
// behind the calls that joined before it.
func (l *lineup) join(t *testing.T, call func() error) {
	t.Helper()

	ended := make(chan error, 1)
	l.calls = append(l.calls, ended)

	go func() { ended <- call() }()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		var waiting int

		if err := l.pool.QueryRow(t.Context(), `
			WITH RECURSIVE line (pid) AS (
			    SELECT $1::int
			    UNION
			    SELECT a.pid FROM line l JOIN pg_stat_activity a ON l.pid = ANY (pg_blocking_pids(a.pid))
			)
			SELECT count(*) - 1 FROM line`, l.holder.Conn().PgConn().PID()).Scan(&waiting); err != nil {
			t.Fatal(err)
		}

		if waiting == len(l.calls) {
			return
		}

		select {
		case err := <-ended:
			t.Fatalf("call %d ended before it waited for the row: %v", len(l.calls), err)
		default:
		}
	}

	t.Fatalf("call %d does not wait for the row", len(l.calls))
}

// release lets the row go and answers each call's error, in the order they joined.
func (l *lineup) release(t *testing.T) []error {
	t.Helper()

	if err := l.holder.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}

	errs := make([]error, len(l.calls))
	for i, ended := range l.calls {
		errs[i] = <-ended
	}

	return errs
}

// place is an order of wanted by a phone number of its own, for a lineup.
func (f fixture) place(t *testing.T, wanted ...order.Wanted) func() error {
	t.Helper()

	contact := order.Contact{Name: "Lan", Phone: phone()}

	return func() error {
		_, err := f.orders.Place(t.Context(), key(), uuid.Nil, contact, wanted)

		return err
	}
}

// testDishesTakenInOneOrder changes an order while another of the same dishes
// is placed. The dishes' names sort against their identifiers, so a change
// that follows the names holds the second dish while it waits for the first,
// and the placing the other way round: PostgreSQL ends one with 40P01.
func testDishesTakenInOneOrder(t *testing.T, f fixture) {
	t.Helper()

	f = f.withOwnPool(t)
	owner := f.as(t, "owner", platform.RoleCustomer)
	shop := f.shop(owner, t, "La Paris")

	for _, c := range []struct {
		what    string
		refused bool
		change  func(o order.Order, third uuid.UUID) error
		// left is how many of the ten units the dish has once one order changed and the other took one.
		left int
	}{
		{"cancelling", false, func(o order.Order, _ uuid.UUID) error {
			_, err := f.orders.Cancel(t.Context(), o.ID, o.Access, "")

			return err
		}, 9},
		{"refusing", false, func(o order.Order, _ uuid.UUID) error {
			_, err := f.orders.Refuse(owner, o.ID, order.RefuseNoShow, "")

			return err
		}, 9},
		{"refusing for a withdrawn dish", false, func(_ order.Order, third uuid.UUID) error {
			return f.orders.RefuseWithdrawnOffer(t.Context(), offer.WithdrawnEvent{OfferID: third})
		}, 9},
		{"reopening", true, func(o order.Order, _ uuid.UUID) error {
			_, err := f.orders.Reopen(owner, o.ID)

			return err
		}, 8},
	} {
		first := f.post(owner, t, shop, "Xôi", 10, 20_000, time.Now())
		second := f.post(owner, t, shop, "Bánh mì", 10, 20_000, time.Now())
		third := f.post(owner, t, shop, "Croissant", 10, 20_000, time.Now())

		if first.ID.String() > second.ID.String() {
			t.Fatalf("the dish posted first has the later identifier: %s, %s", first.ID, second.ID)
		}

		o, err := f.orders.Place(t.Context(), key(), uuid.Nil, f.someone, []order.Wanted{{first.ID, 1}, {second.ID, 1}, {third.ID, 1}})
		if err != nil {
			t.Fatal(err)
		}

		if c.refused {
			if _, err := f.orders.Refuse(owner, o.ID, order.RefuseNoShow, ""); err != nil {
				t.Fatal(err)
			}
		}

		line := f.hold(t, lockOfferRow, first.ID)
		line.join(t, f.place(t, order.Wanted{OfferID: first.ID, Units: 1}, order.Wanted{OfferID: second.ID, Units: 1}))
		line.join(t, func() error { return c.change(o, third.ID) })

		if err := errors.Join(line.release(t)...); err != nil {
			t.Errorf("%s while the same dishes are ordered: %v", c.what, err)
		}

		if a, b := f.unitsLeft(owner, t, first.ID), f.unitsLeft(owner, t, second.ID); a != c.left || b != c.left {
			t.Errorf("units left after %s: %d and %d, want %d of each", c.what, a, b, c.left)
		}
	}
}

// testOrderEndsOnceAtOnce cancels one order twice and hands it over at once:
// the first to come ends it, and the others find it ended.
func testOrderEndsOnceAtOnce(t *testing.T, f fixture) {
	t.Helper()

	f = f.withOwnPool(t)
	owner := f.as(t, "owner", platform.RoleCustomer)
	shop := f.shop(owner, t, "La Paris")
	croissant := f.post(owner, t, shop, "Croissant", 10, 20_000, time.Now())

	// Units another order holds: given back twice, a unit shows only below the offer's own number.
	f.placeFor(t, phone(), croissant.ID, 5)

	for _, c := range []struct {
		what          string
		handOverFirst bool
		status        order.Status
		back          int
	}{
		{"cancelled first", false, order.StatusCancelled, 1},
		{"handed over first", true, order.StatusCollected, 0},
	} {
		o := f.placeFor(t, phone(), croissant.ID, 1)
		before := f.unitsLeft(owner, t, croissant.ID)

		cancel := func() error {
			_, err := f.orders.Cancel(t.Context(), o.ID, o.Access, "")

			return err
		}
		handOver := func() error {
			_, err := f.orders.HandOver(owner, o.ID)

			return err
		}

		line := f.hold(t, lockOrderRow, o.ID)

		if c.handOverFirst {
			line.join(t, handOver)
			line.join(t, cancel)
			line.join(t, cancel)
		} else {
			line.join(t, cancel)
			line.join(t, cancel)
			line.join(t, handOver)
		}

		errs := line.release(t)
		if errs[0] != nil {
			t.Errorf("%s: the first call: %v", c.what, errs[0])
		}

		mustFail(t, c.what+": a cancellation after it", errs[1], order.ErrCancelTooLate)

		last := order.ErrTransitionNotAllowed
		if c.handOverFirst {
			last = order.ErrCancelTooLate
		}

		mustFail(t, c.what+": the last call", errs[2], last)

		if got := f.unitsLeft(owner, t, croissant.ID) - before; got != c.back {
			t.Errorf("%s: %d units came back, want %d", c.what, got, c.back)
		}

		if read, err := f.orders.Get(owner, o.ID, ""); err != nil || read.Status != c.status {
			t.Errorf("%s: the order is %s, %v; want %s", c.what, read.Status, err, c.status)
		}
	}
}

// testPromotionBudgetAtOnce places orders of different dishes by different
// phone numbers at once, so neither an offer's row nor a phone number's lock
// lines them up and only the promotion's row keeps them within its budget.
func testPromotionBudgetAtOnce(t *testing.T, f fixture) {
	t.Helper()

	const budget = 20_000

	f = f.withOwnPool(t)
	owner := f.as(t, "owner", platform.RoleCustomer)
	shop := f.shop(owner, t, "Panda Chef")
	p := f.promote(t, programme(budget, shop))
	names := []string{"Bánh bao", "Há cảo", "Xíu mại", "Sủi cảo"}
	line := f.hold(t, lockPromotionRow, p.ID)

	for _, name := range names {
		dish := f.post(owner, t, shop, name, 10, 20_000, time.Now())
		line.join(t, f.place(t, order.Wanted{OfferID: dish.ID, Units: 2}))
	}

	if err := errors.Join(line.release(t)...); err != nil {
		t.Fatal(err)
	}

	read, err := f.orders.Promotion(f.as(t, "admin", platform.RoleAdmin), p.ID)
	if err != nil {
		t.Fatal(err)
	}

	if u := read.Use; u.HeldVND != budget || u.Orders != 2 {
		t.Errorf("%d orders at once took %d VND off in %d of them, want the budget of %d in 2", len(names), u.HeldVND, u.Orders, budget)
	}
}

// testUnitsChangedAtOnce has a store change a dish's units while an order
// takes or returns some: the change counts from what the order left.
func testUnitsChangedAtOnce(t *testing.T, f fixture) {
	t.Helper()

	f = f.withOwnPool(t)
	owner := f.as(t, "owner", platform.RoleCustomer)
	shop := f.shop(owner, t, "La Paris")

	for _, c := range []struct {
		what        string
		cancels     bool
		to          int
		err         error
		units, left int
	}{
		{"raised while an order takes three", false, 15, nil, 15, 10},
		{"lowered while an order takes three", false, 7, nil, 7, 2},
		{"lowered below what an order takes", false, 4, offer.ErrChangeNotAllowed, 10, 5},
		{"raised while an order gives two back", true, 15, nil, 15, 15},
	} {
		dish := f.post(owner, t, shop, "Croissant", 10, 20_000, time.Now())
		two := f.placeFor(t, phone(), dish.ID, 2)
		line := f.hold(t, lockOfferRow, dish.ID)

		if c.cancels {
			line.join(t, func() error {
				_, err := f.orders.Cancel(t.Context(), two.ID, two.Access, "")

				return err
			})
		} else {
			line.join(t, f.place(t, order.Wanted{OfferID: dish.ID, Units: 3}))
		}

		line.join(t, func() error {
			_, err := f.offers.Change(owner, dish.ID, offer.Change{Units: &c.to})

			return err
		})

		errs := line.release(t)
		if errs[0] != nil {
			t.Errorf("%s: the order: %v", c.what, errs[0])
		}

		mustFail(t, c.what+": the change", errs[1], c.err)

		if got, err := f.offers.Get(owner, dish.ID); err != nil || got.Units != c.units || got.UnitsLeft != c.left {
			t.Errorf("%s: %d units, %d left, %v; want %d and %d", c.what, got.Units, got.UnitsLeft, err, c.units, c.left)
		}
	}
}
