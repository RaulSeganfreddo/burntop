package status

import (
	"strings"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// The whole document, with made-up values: other programs depend on it.
func TestWriteJSON(t *testing.T) {
	at := time.Date(2030, 1, 10, 13, 0, 0, 987_000_000, time.FixedZone("", 3600))
	used := 12.5
	providers := []Provider{
		{
			ID: "one", Name: "One", Plan: "Made-up", Hint: "made-up hint",
			View: store.View{
				Subscription: &store.Subscription{Subscription: provider.Subscription{State: provider.SubActive}, ObservedAt: at},
				Quotas: []store.Quota{
					{Quota: provider.Quota{Window: "5h", UsedPercent: &used, ResetsAt: at.Add(time.Hour)}, ObservedAt: at},
					{Quota: provider.Quota{Window: "7d"}, ObservedAt: at},
				},
			},
		},
		{
			ID: "two", Name: "Two <&>",
			Plan: "not this one", Hint: "not shown",
			View: store.View{
				Subscription: &store.Subscription{Subscription: provider.Subscription{State: provider.SubInactive, Plan: "Reported"}, ObservedAt: at},
				Balances:     []store.Balance{{Balance: provider.Balance{Currency: "USD", Total: 7_100_000}, ObservedAt: at}},
				Reads: []store.ReadStatus{
					{Source: "balance", TriedAt: at, OKAt: at},
					{Source: "spend", Label: "home", TriedAt: at, Problem: "access denied"},
					{Source: "spend", Label: "work", TriedAt: at.Add(time.Hour), OKAt: at, Problem: "too many requests"},
				},
			},
			Spend: []Spend{{
				Currency: "USD", Estimated: true, ReadAt: at,
				// Nothing is known before a time: the amount is partial too.
				Total: Amounts{{Known: true}, {Known: true, Value: 420_001, Since: at}, {Value: 5}},
			}, {
				Currency: "EUR", ReadAt: at,
				Total: Amounts{{Known: true, Value: 1}, {Known: true, Value: 2, Partial: true}, {Known: true, Value: 3}},
				Keys:  []KeySpend{{Label: "home"}},
			}},
		},
	}
	var out strings.Builder
	if err := WriteJSON(&out, providers, at); err != nil {
		t.Fatal(err)
	}
	const want = `{
  "version": 1,
  "generated_at": "2030-01-10T12:00:00Z",
  "providers": [
    {
      "id": "one",
      "name": "One",
      "plan": "Made-up",
      "subscription": {
        "state": "active",
        "observed_at": "2030-01-10T12:00:00Z"
      },
      "quotas": [
        {
          "window": "5h",
          "used_percent": 12.5,
          "resets_at": "2030-01-10T13:00:00Z",
          "observed_at": "2030-01-10T12:00:00Z"
        },
        {
          "window": "7d",
          "used_percent": null,
          "resets_at": null,
          "observed_at": "2030-01-10T12:00:00Z"
        }
      ],
      "balances": [],
      "spend": [],
      "problems": [],
      "hint": "made-up hint"
    },
    {
      "id": "two",
      "name": "Two <&>",
      "plan": "Reported",
      "subscription": {
        "state": "inactive",
        "observed_at": "2030-01-10T12:00:00Z"
      },
      "quotas": [],
      "balances": [
        {
          "currency": "USD",
          "total_micros": 7100000,
          "observed_at": "2030-01-10T12:00:00Z"
        }
      ],
      "spend": [
        {
          "currency": "USD",
          "estimated": true,
          "read_at": "2030-01-10T12:00:00Z",
          "periods": [
            {
              "days": 1,
              "amount_micros": 0,
              "partial": false,
              "since": null
            },
            {
              "days": 7,
              "amount_micros": 420001,
              "partial": true,
              "since": "2030-01-10T12:00:00Z"
            },
            {
              "days": 30,
              "amount_micros": null,
              "partial": false,
              "since": null
            }
          ],
          "keys": []
        },
        {
          "currency": "EUR",
          "estimated": false,
          "read_at": "2030-01-10T12:00:00Z",
          "periods": [
            {
              "days": 1,
              "amount_micros": 1,
              "partial": false,
              "since": null
            },
            {
              "days": 7,
              "amount_micros": 2,
              "partial": true,
              "since": null
            },
            {
              "days": 30,
              "amount_micros": 3,
              "partial": false,
              "since": null
            }
          ],
          "keys": [
            {
              "label": "home",
              "read_at": null,
              "periods": [
                {
                  "days": 1,
                  "amount_micros": null,
                  "partial": false,
                  "since": null
                },
                {
                  "days": 7,
                  "amount_micros": null,
                  "partial": false,
                  "since": null
                },
                {
                  "days": 30,
                  "amount_micros": null,
                  "partial": false,
                  "since": null
                }
              ]
            }
          ]
        }
      ],
      "problems": [
        {
          "source": "spend",
          "label": "home",
          "problem": "access denied",
          "tried_at": "2030-01-10T12:00:00Z",
          "ok_at": null
        },
        {
          "source": "spend",
          "label": "work",
          "problem": "too many requests",
          "tried_at": "2030-01-10T13:00:00Z",
          "ok_at": "2030-01-10T12:00:00Z"
        }
      ],
      "hint": null
    }
  ]
}
`
	if out.String() != want {
		t.Errorf("got %s", out.String())
	}
}

func TestWriteJSONWithNothingToShow(t *testing.T) {
	var out strings.Builder
	if err := WriteJSON(&out, nil, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"version\": 1,\n  \"generated_at\": \"1970-01-01T00:00:00Z\",\n  \"providers\": []\n}\n"; out.String() != want {
		t.Errorf("got %s", out.String())
	}
}
