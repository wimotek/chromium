module github.com/wimotek/chromium-sync-saas

go 1.23

require (
	github.com/go-sql-driver/mysql v1.8.1
	github.com/golang-jwt/jwt/v5 v5.2.1
	github.com/gorilla/websocket v1.5.3
	github.com/wimotek/hubcore v0.0.0
	golang.org/x/crypto v0.31.0
	modernc.org/sqlite v1.34.4
)

replace github.com/wimotek/hubcore => ../../../common/hubcore
