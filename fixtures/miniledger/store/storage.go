// Package store mirrors a one-concrete-type store layer: a single
// Storage struct whose methods (17 here, hundreds in a large service) satisfy every
// per-table interface in ifaces.go plus each app package's locally declared
// Storage interface — the VTA SCC enlarger at real scale.
package store

import "example.com/miniledger/db"

type Storage struct{ db *db.DB }

func New(d *db.DB) *Storage { return &Storage{db: d} }
