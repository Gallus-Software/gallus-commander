# Local copy of ftpserverlib

This is `github.com/fclairamb/ftpserverlib` v0.33.3 (MIT, see LICENSE) without
its tests, used only by `internal/ftptest` for the FTP/FTPS tests.

One change: passive-mode data listeners bind to `127.0.0.1` instead of all
interfaces (`transfer_pasv.go`, `passive_multiplexer.go`). Listening on all
interfaces made the Windows firewall ask for permission every time `go test`
built a new test executable. The tests only talk to the loopback address.
