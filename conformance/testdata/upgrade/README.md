# RC2 to v1 SQLite upgrade contract

Build write_rc2.go in an independent Go module that requires
github.com/godeps/gopi v1.0.0-rc.2 (no replace). Run it with a new disposable
database path. Then build read_v1.go against the v1 module and run it with
the same path. Build each file separately with go run FILE DATABASE.
Both use deterministic data and no real provider credentials. The reader
panics if any provider dispatch occurs. The database is disposable.
