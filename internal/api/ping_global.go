package api

import "discoverypro/internal/pingx"

// PingDB is initialized in server.go when Ping v2 is enabled.
var PingDB *pingx.DB

// PingV2Global holds the ping v2 instance when initialized.
var PingV2Global *PingV2
