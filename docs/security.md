# Security

- **Use a subdomain.** Penpot runs plugin panels in a frame that keeps its own origin. A panel on Penpot's address could use your Penpot session, so the service refuses to start there.
- **Use HTTPS.** The panel password is sent with each request. The container port is bound to `127.0.0.1`; put a TLS proxy in front of it.
- **Password.** It is kept in memory while the panel is open. Ten wrong attempts from one address block it for 15 minutes. Set `TRUST_PROXY=true` only behind a proxy that sets `X-Forwarded-For`, or anyone can fake their address.
- **Penpot token.** It is only sent to `PENPOT_URL`. It acts as its owner, so create it on an account that has just the teams you want to sync.
- **Git token.** Git reads it through an askpass helper, so it is not in the remote address or the process list. Limit it to one repository.
- **SSH.** Host keys must already be in `GIT_KNOWN_HOSTS_FILE`.
- **The repository has your designs in readable form.** Keep it private.
- **Archives.** Exports with paths outside their folder, Git metadata or oversized contents are rejected.
