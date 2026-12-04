# Genuine closed v17 predecessor

Captured before #171 producer edits from unmodified runtime sources at
`40453691513c671024009e6e768193b688ae8d45`, Go 1.27.4 linux/amd64.
Build: `go build -o /tmp/backlot-171-evidence/backlot-v17 ./cmd/backlot`.
Binary SHA-256: `e13fabf48dcac167620fa513000dc2e37eedc749c5286646bf1288103a388c7c`.
Closed database SHA-256: `a37fc8d5a7af1a22744b1a39f59d9be61f5f764ac2ca16a7afb339e58c134ddf`.

The capture prepares a persistent scene and completes/stops a native job using
private HOME/XDG/registry and explicit machine configuration. Authenticated daemon
shutdown joined exit zero; socket absence was verified and the private runtime
root removed. No Docker, SQL, Caddy or trust effects occurred.

Regenerate with the pinned producer:
`python3 capture.py /absolute/producer /absolute/private/evidence`.
Preserve original bytes; regenerated identities and paths differ. Raw evidence
is at `/tmp/backlot-171-evidence/v17`. Tests open passive temporary copies.
