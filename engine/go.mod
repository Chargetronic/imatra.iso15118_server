module github.com/chargetronic/imatra.iso15118_server/engine

go 1.26.11

// golang.org/x/* from their official GitHub mirrors (same code; builds in networks
// that reach GitHub but not golang.org).
replace golang.org/x/net => github.com/golang/net v0.44.0

replace golang.org/x/sync => github.com/golang/sync v0.17.0

require (
	github.com/eclipse/paho.mqtt.golang v1.5.2
	github.com/lib/pq v1.12.3
)

require (
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/gorilla/websocket v1.5.4-0.20240701034025-d67f41855da4 // indirect
	github.com/redis/go-redis/v9 v9.24.1
	golang.org/x/net v0.55.0 // indirect
	golang.org/x/sync v0.19.0 // indirect
)
