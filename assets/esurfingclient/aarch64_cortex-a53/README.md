# ESurfingClient vendored binary

This directory contains the OpenWrt `aarch64_cortex-a53` client binary embedded into the OneNetShare APK.

- Upstream: https://github.com/BadGhost520/ESurfingClient-CVersion
- Tag: `v2.3.2-r1`
- Asset: `esurfingclient_2.3.2-1_aarch64_cortex-a53.ipk`
- Asset SHA256: `0e04cfe4bd635c954f8fa3763dca142f11096b669197d5a29be8252c6860dcd8`
- Binary path in upstream asset: `./data.tar.gz` → `./usr/bin/esurfingclient`
- License: Apache-2.0, see `LICENSE`

OneNetShare does not bundle the upstream init script, UCI config, LuCI app, or persistent `/etc/esurfingclient` configuration. It launches the vendored binary from its own procd service using an encrypted credential file decrypted to tmpfs at runtime.
