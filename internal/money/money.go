// Package money holds amounts as integers, in millionths of a currency unit.
package money

import (
	"errors"
	"math/big"
	"regexp"
)

// Micros is an amount in millionths of a currency unit.
type Micros int64

// Unit is one unit of a currency, such as one dollar.
const Unit Micros = 1_000_000

var (
	// The exponent is short, so that a hostile number cannot fill the memory.
	number = regexp.MustCompile(`^-?[0-9]{1,30}(\.[0-9]{1,30})?([eE][+-]?[0-9]{1,2})?$`)
	half   = big.NewRat(1, 2)

	errNotAnAmount = errors.New("not an amount")
)

// Parse reads a decimal number, as found in a JSON number or string, without
// going through a float. It rounds to the nearest millionth, halves away from
// zero.
func Parse(s string) (Micros, error) {
	if !number.MatchString(s) {
		return 0, errNotAnAmount
	}
	amount, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0, errNotAnAmount
	}
	amount.Mul(amount, new(big.Rat).SetInt64(int64(Unit)))
	negative := amount.Sign() < 0
	amount.Abs(amount).Add(amount, half)
	whole := new(big.Int).Quo(amount.Num(), amount.Denom())
	if negative {
		whole.Neg(whole)
	}
	if !whole.IsInt64() {
		return 0, errNotAnAmount
	}
	return Micros(whole.Int64()), nil
}
