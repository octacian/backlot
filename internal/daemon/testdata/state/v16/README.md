# Genuine closed v16 predecessor

Produced before #162 producer changes from the unmodified Go sources at commit
`deed05e3a6191c6c92f8b4c17d5d7676dc9390f0`, Go 1.27.4 linux/amd64,
The worktree had an untracked proposed ADR, so embedded VCS metadata says
`+dirty`; no runtime producer sources had been edited. No clean-tree build is
claimed. Built using `go build -o /tmp/backlot-162-evidence/backlot-v16 ./cmd/backlot`.
Producer binary SHA-256: `e16b1add5aecc548ce237115ca5d747bcebd605febbbe5a6523c7ef6aead30e5`.
Closed database SHA-256: `eb19cf731c147ee9a2048c67d6b4d11aa2a67b1aaf7c1ade0d7a9e035cbbf502`.

The fixture prepares one persistent scene and runs/stops a second native job.
Private HOME/XDG/registry and explicit machine configuration isolate the capture.
Authenticated daemon shutdown joined exit zero and verified socket absence before
copying the database; the owned runtime root was removed. No Docker, SQL, Caddy
or trust effects were used. Tests open passive temporary copies and do not contact
these historical paths or manufacture container completion facts.

To regenerate, build the pinned unmodified producer and run
`python3 capture.py /absolute/producer /absolute/private/evidence`.
Keep the original fixture bytes; regenerated IDs, paths and hashes differ.
Raw commands and summary remain at `/tmp/backlot-162-evidence/v16`.
