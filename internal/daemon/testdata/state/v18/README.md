# Genuine closed v18 predecessor

Captured before #197 runtime edits from unchanged producer sources at
`e1e77a1f42e0c640cb02a6147db9ea5bbab38573`, Go 1.27.3 linux/amd64.
Build: `go build -o /tmp/backlot-197-predecessor ./cmd/backlot`.
Binary SHA-256: `a796d519eb363aa307b91b7f5cd8ac3ec8c1500fe7678a45c833cd9bdcb908f3`.
Closed database SHA-256: `a4c438d6d22f9f1c176157c88cfbd3f562095f67827d04908c5c5569f0294ad1`.

The capture prepares a persistent scene and completes/stops a native job with
private HOME/XDG/registry and explicit machine configuration. Authenticated daemon
shutdown joined exit zero, socket absence was verified and the private runtime
root removed. No Docker, SQL, Caddy or trust effects occurred.

Regenerate using the pinned producer:
`python3 capture.py /absolute/producer /absolute/private/evidence`.
Preserve original bytes; regenerated identities and paths differ. Raw capture
and cleanup evidence is at `/tmp/backlot-197-evidence/v18`. Tests open private
copies without launching retained workloads.
