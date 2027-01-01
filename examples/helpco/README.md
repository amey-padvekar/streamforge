# HelpCo

A made-up support company that builds StreamForge into its own product. A customer asks for help, and staff see and control the customer's screen without leaving HelpCo's page.

- `server.mjs`: HelpCo's backend. It creates sessions and hands each side only the token it needs.
- `customer.mjs`: stands in for HelpCo's desktop app. It starts the StreamForge agent.
- `index.html`: the staff page, using `@streamforge/viewer`.

## Run it

You need macOS 14 or later, Node 22, Go and Rust. From the repository root:

```bash
(cd web/viewer && npm install && npm run build)
cargo build --release --manifest-path agent-rs/Cargo.toml
go run ./cmd/server                                # terminal 1
node examples/helpco/server.mjs                    # terminal 2
node examples/helpco/customer.mjs --allow-control  # terminal 3
```

The last command shares your real screen until you press Ctrl+C, and lets the staff page control it. Leave out `--allow-control` to only show it. Then open http://localhost:3000 and choose the customer.

If the StreamForge server has an `API_KEY`, start HelpCo's server with the same value in `STREAMFORGE_API_KEY`. `STREAMFORGE_URL` sets the server's address.

Staff do not sign in, so HelpCo's server accepts connections from this computer only. Add a login before you reuse it.
