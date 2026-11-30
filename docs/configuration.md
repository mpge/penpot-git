# Configuration

Settings are environment variables. Secrets are read from files named by the `_FILE` variables. They are never read from the environment itself.

| Variable               | Required    | Default              | Meaning                                                        |
| ---------------------- | ----------- | -------------------- | -------------------------------------------------------------- |
| `PENPOT_URL`           | Yes         |                      | Address you open Penpot at                                     |
| `PENPOT_TOKEN_FILE`    | Yes         |                      | Penpot access token                                            |
| `GIT_REMOTE`           |             |                      | HTTPS or SSH address to push to. Empty keeps commits local     |
| `GIT_BRANCH`           |             | `main`               | Branch to push                                                 |
| `GIT_TOKEN_FILE`       | HTTPS       |                      | Token that can push                                            |
| `GIT_USERNAME`         |             | `x-access-token`     | User name for the token                                        |
| `GIT_SSH_KEY_FILE`     | SSH         |                      | Private key without a passphrase                               |
| `GIT_KNOWN_HOSTS_FILE` | SSH         |                      | Host keys to trust                                             |
| `GIT_AUTHOR_NAME`      |             | `penpot-git`         | Commit author                                                  |
| `GIT_AUTHOR_EMAIL`     |             | `penpot-git@localhost` | Commit email                                                 |
| `PANEL_URL`            | For `serve` |                      | HTTPS address of the panel, on a different host than Penpot    |
| `PANEL_PASSWORD_FILE`  | For `serve` |                      | Panel password, at least 16 characters                         |
| `TRUST_PROXY`          |             | `false`              | Read the client address from `X-Forwarded-For`                 |
| `SCHEDULE`             |             | `03:00`              | A daily time, an interval such as `6h`, or `off`               |
| `TZ`                   |             | UTC                  | Time zone for the daily time                                   |
| `LISTEN`               |             | `:8090`              | Address to listen on                                           |
| `DATA_DIR`             |             | `data`               | Working copy                                                   |
| `ALLOW_EMPTY`          |             | `false`              | Allow a run that would remove every design                     |

## What is included

Every file in every project the token's owner can edit. Files you can only view are skipped, because Penpot's list leaves them out. Each export includes the shared libraries the file uses.

Files deleted in Penpot are removed from the next commit and stay in the Git history. If any export fails, nothing is committed.

## Repository layout

```text
designs/
  penpot-git.json                     every file and its folder
  <team>/<project>/<name>--<id>/
    manifest.json
    files/...                         pages, shapes, components, colors
    objects/...                       images
```

Only `designs/` is written, so you can keep your own files next to it. Pushes are never forced.
