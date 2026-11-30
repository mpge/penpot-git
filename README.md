# penpot-git

Keeps your Penpot designs in a Git repository. It exports every file you can edit, commits what changed and pushes it on a schedule or when you press a button in Penpot.

Each file becomes a folder of formatted JSON, so Git shows which shapes changed. You can rebuild a `.penpot` file from any commit.

If you also want database backups, SFTP or downloads, use [penpot-backup](https://github.com/mpge/penpot-backup).

## Run it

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

## More

- [Configuration](docs/configuration.md)
- [Restore a design](docs/restore.md)
- [Security](docs/security.md)
