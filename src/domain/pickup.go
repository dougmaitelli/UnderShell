package domain

import "errors"

// ErrPickupUncertain means the store may have committed. Resolve the same
// receipt before returning the item to the world or exposing the inventory.
var ErrPickupUncertain = errors.New("pickup commit outcome is unknown")
