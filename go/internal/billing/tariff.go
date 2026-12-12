package billing

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"time"
)

// Price is the price per kWh (VAT included) from a day on.
type Price struct {
	From   time.Time // first instant it applies; zero: since always
	PerKWh *big.Rat  // CHF per kWh, VAT included
}

// Tariff holds the prices, sorted by From, and the VAT rate.
type Tariff struct {
	Prices     []Price
	VATPercent *big.Rat // e.g. 8.1
}

// Flat returns a tariff with one price that always applies.
func Flat(perKWh, vatPercent *big.Rat) Tariff {
	return Tariff{Prices: []Price{{PerKWh: perKWh}}, VATPercent: vatPercent}
}

// PriceAt returns the index of the price that applies at t.
func (t Tariff) PriceAt(at time.Time) (int, bool) {
	for i := len(t.Prices) - 1; i >= 0; i-- {
		if !at.Before(t.Prices[i].From) {
			return i, true
		}
	}
	return 0, false
}

// Line is the energy of a bill charged at one price at one installation.
type Line struct {
	InstallationID   string
	InstallationName string
	Price            Price
	Until            time.Time // start of the next price; zero: none
	EnergyKWh        *big.Rat
	Net              int64 // Rappen, VAT excluded; the lines add up to Amount.Net
}

// Bill is the energy of one user and period, priced per session.
type Bill struct {
	Lines         []Line // by installation, then price
	Installations int    // number of installations in Lines
	EnergyKWh     *big.Rat
	Amount
}

// Bill prices each session at the price that applies when it ended. The
// total is rounded once to 5 Rappen, the VAT is split off it, and the net
// amount is shared among the lines in proportion to their exact amounts.
func (t Tariff) Bill(sessions []Session) (Bill, error) {
	type key struct {
		inst  string
		price int
	}
	byKey := map[key]*Line{}
	names := map[string]string{}
	for _, s := range sessions {
		i, ok := t.PriceAt(s.EndedAt)
		if !ok {
			return Bill{}, fmt.Errorf("no price for the session %s that ended %s (the first price starts %s)",
				s.ID, s.EndedAt.Format(time.RFC3339), t.Prices[0].From.Format("2006-01-02"))
		}
		k := key{s.InstallationID, i}
		l := byKey[k]
		if l == nil {
			l = &Line{InstallationID: s.InstallationID, Price: t.Prices[i], EnergyKWh: new(big.Rat)}
			if i+1 < len(t.Prices) {
				l.Until = t.Prices[i+1].From
			}
			byKey[k] = l
		}
		l.EnergyKWh.Add(l.EnergyKWh, s.EnergyKWh)
		if s.InstallationName != "" {
			names[s.InstallationID] = s.InstallationName
		}
	}
	keys := make([]key, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if names[a.inst] != names[b.inst] {
			return names[a.inst] < names[b.inst]
		}
		if a.inst != b.inst {
			return a.inst < b.inst
		}
		return a.price < b.price
	})

	b := Bill{EnergyKWh: new(big.Rat)}
	insts := map[string]bool{}
	exact := make([]*big.Rat, len(keys)) // CHF, VAT included
	total := new(big.Rat)
	for n, k := range keys {
		l := *byKey[k]
		l.InstallationName = names[k.inst]
		insts[k.inst] = true
		b.Lines = append(b.Lines, l)
		b.EnergyKWh.Add(b.EnergyKWh, l.EnergyKWh)
		exact[n] = new(big.Rat).Mul(l.EnergyKWh, l.Price.PerKWh)
		total.Add(total, exact[n])
	}
	b.Installations = len(insts)
	// Rappen rounded to a multiple of 5: round(chf * 20) * 5.
	b.Amount = t.Split(roundHalfUp(new(big.Rat).Mul(total, big.NewRat(20, 1))) * 5)
	shares, err := share(b.Net, exact, total)
	if err != nil {
		return Bill{}, err
	}
	for n := range b.Lines {
		b.Lines[n].Net = shares[n]
	}
	return b, nil
}

// share splits amount (Rappen, not negative) in proportion to weights
// (largest remainder method), so the parts add up to amount exactly.
func share(amount int64, weights []*big.Rat, total *big.Rat) ([]int64, error) {
	out := make([]int64, len(weights))
	if len(weights) == 0 || total.Sign() == 0 {
		if amount != 0 {
			return nil, errors.New("amount without energy")
		}
		return out, nil
	}
	type rest struct {
		n   int
		rem *big.Rat
	}
	rests := make([]rest, len(weights))
	left := amount
	for n, w := range weights {
		r := new(big.Rat).Quo(new(big.Rat).Mul(big.NewRat(amount, 1), w), total)
		q := new(big.Int).Quo(r.Num(), r.Denom())
		out[n] = q.Int64()
		left -= out[n]
		rests[n] = rest{n, new(big.Rat).Sub(r, new(big.Rat).SetInt(q))}
	}
	sort.SliceStable(rests, func(i, j int) bool { return rests[i].rem.Cmp(rests[j].rem) > 0 })
	for k := 0; left > 0; k++ {
		out[rests[k%len(rests)].n]++
		left--
	}
	return out, nil
}
