# Native OPAQUE runtime

These files are bundled into every client. Login never downloads WASM or bridge
code from the platform. The WebView only performs local OPAQUE operations;
native HTTP layers own begin/finish requests and HttpOnly cookies.

Canonical inputs live in `vbase/ui/assets`. After changing the WASM or bridge,
run `bash client-bridge/sync-opaque.sh` from the aic-pod repository to update all
client copies. `VBASE_UI` may point at another vbase UI assets directory.
