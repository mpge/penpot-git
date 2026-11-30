# Install

You need Penpot 2.12 or newer with access tokens enabled, and a private Git repository.

1. In Penpot, create an access token and save it in `secrets/penpot-token`.
2. Save a Git token that can push in `secrets/git-token`, and a password of at least 16 characters in `secrets/panel-password`.
3. Let the container's user read them: `sudo chown -R 10001 secrets && sudo chmod -R go= secrets`. Then edit the addresses in `compose.yaml`.
4. Start it:

    ```bash
    docker compose up -d --build
    ```

To sync once without Docker, set the same variables and run `penpot-git sync "What changed"`.

## Add the plugin

Serve port 8090 over HTTPS on its own subdomain, then add `https://your-subdomain/manifest.json` in Penpot's plugin manager. The panel asks for the panel password each time it opens.

Set `TRUSTED_PROXIES` in `compose.yaml` to the address your proxy connects from. If it is missing, the log names it the first time someone signs in.

[Security](security.md) explains why it needs a subdomain.

## Without the panel

Run `penpot-git sync` from cron or another scheduler. It needs no open port and no subdomain, and only `PENPOT_URL`, `PENPOT_TOKEN_FILE` and the Git settings.
