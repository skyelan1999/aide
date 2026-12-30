# Pinned host source staging

The source launcher stages `<sha256>.tar.gz` or `<tarSha256>.tar` here after
verifying the corresponding digest in `docker/codex-host-source.json`.
Online preparation tries GitHub codeload, then a shallow Git fetch from AtomGit,
then the Gitee archive. The Git path exports the pinned commit into a tar file.
When updating the lock, compute `tarSha256` over the decompressed, verified
GitHub tarball. It covers the entire archive without platform-specific gzip bytes.

Archives are generated, ignored by
Git, and copied into Docker build context for offline component compilation.
They are never trusted without checking the lock checksum again.

For direct Docker or native Windows source builds, prepare this directory on a
network-connected machine with `python3 scripts/build-codex-host.py --prepare-only`,
or place the exact pinned source archive here under its SHA-256 filename.
Without a staged archive, Docker falls back to its verified source cache and a
bounded download attempt. Existing runtime/release packages do not download source.
