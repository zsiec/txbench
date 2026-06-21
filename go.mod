module github.com/zsiec/txbench

go 1.25.0

require (
	github.com/datarhei/gosrt v0.0.0
	github.com/zsiec/impair v0.0.0
	github.com/zsiec/loom v0.0.0
	github.com/zsiec/ristgo v0.0.0
	github.com/zsiec/srtgo v0.0.0
)

require (
	github.com/benburkert/openpgp v0.0.0-20160410205803-c2471f86866c // indirect
	golang.org/x/crypto v0.53.0 // indirect
	golang.org/x/net v0.56.0 // indirect
	golang.org/x/sys v0.46.0 // indirect
)

// Local development uses the sibling repos checked out next to this one. For a
// reproducible build, replace these with published, tagged versions (see README,
// "Building from source").
replace github.com/datarhei/gosrt => ../gosrt

replace github.com/zsiec/srtgo => ../srtgo

replace github.com/zsiec/impair => ../impair

replace github.com/zsiec/ristgo => ../ristgo

replace github.com/zsiec/loom => ../loom
