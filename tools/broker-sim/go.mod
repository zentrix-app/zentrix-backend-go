module github.com/zentrix-app/zentrix-backend-go/tools/broker-sim

go 1.27.2

replace github.com/zentrix-app/zentrix-backend-go/pkg/core => ../../pkg/core

require (
	github.com/coreos/go-oidc/v3 v3.21.0
	github.com/golang-jwt/jwt/v5 v5.3.1
	github.com/shopspring/decimal v1.4.0
	github.com/zentrix-app/zentrix-backend-go/pkg/core v0.0.0-00010101000000-000000000000
	golang.org/x/crypto v0.58.0
	golang.org/x/oauth2 v0.37.0
)

require (
	github.com/go-jose/go-jose/v4 v4.1.4 // indirect
	github.com/google/uuid v1.6.0 // indirect
)
