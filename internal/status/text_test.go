package status

import (
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

func TestAmount(t *testing.T) {
	for _, c := range []struct {
		value    money.Micros
		currency string
		want     string
	}{
		{0, "USD", "$0.00"},
		{49, "USD", "<$0.0001"},
		{-49, "USD", "-<$0.0001"},
		{420_050, "USD", "$0.4201"},
		{999_999, "USD", "$1.0000"},
		{7_104_999, "USD", "$7.10"},
		{7_105_000, "EUR", "€7.11"},
		{-3_550_000, "USD", "-$3.55"},
		{12_000_000, "CNY", "12.00 CNY"},
	} {
		if got := amount(c.value, c.currency); got != c.want {
			t.Errorf("amount(%d, %s) = %q, want %q", c.value, c.currency, got, c.want)
		}
	}
}

func TestSpan(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second:              "less than 1m",
		59 * time.Minute:              "59m",
		time.Hour:                     "1h",
		23*time.Hour + 59*time.Minute: "23h 59m",
		48 * time.Hour:                "2d",
		75*time.Hour + 10*time.Minute: "3d 3h",
	} {
		if got := span(d); got != want {
			t.Errorf("span(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestKind(t *testing.T) {
	sub := func(state provider.SubState, plan string) *store.Subscription {
		return &store.Subscription{Subscription: provider.Subscription{State: state, Plan: plan}}
	}
	balance := []store.Balance{{}}
	for _, c := range []struct {
		view store.View
		want string
	}{
		{store.View{}, ""},
		{store.View{Balances: balance}, "PAYG"},
		{store.View{Balances: balance, Subscription: sub(provider.SubInactive, "")}, "PAYG"},
		{store.View{Balances: balance, Subscription: sub(provider.SubActive, "")}, "Sub+PAYG"},
		// Not knowing is not the same as having no subscription.
		{store.View{Balances: balance, Subscription: sub(provider.SubUnknown, "")}, "subscription unknown"},
		{store.View{Subscription: sub(provider.SubActive, "EDU")}, "EDU"},
		{store.View{Subscription: sub(provider.SubInactive, "FREE")}, "FREE"},
		{store.View{Subscription: sub(provider.SubActive, "")}, "active"},
	} {
		if got := kind(Provider{View: c.view}); got != c.want {
			t.Errorf("kind(%+v) = %q, want %q", c.view, got, c.want)
		}
	}
}

func TestPlanOfTheConfiguration(t *testing.T) {
	active := &store.Subscription{Subscription: provider.Subscription{State: provider.SubActive}}
	for _, c := range []struct {
		view store.View
		want string
	}{
		{store.View{}, "Max"},
		{store.View{Subscription: active}, "Max"},
		// What the provider reports comes first.
		{store.View{Subscription: &store.Subscription{Subscription: provider.Subscription{State: provider.SubActive, Plan: "Pro"}}}, "Pro"},
	} {
		if got := kind(Provider{Plan: "Max", View: c.view}); got != c.want {
			t.Errorf("kind(%+v) = %q, want %q", c.view, got, c.want)
		}
	}
}
