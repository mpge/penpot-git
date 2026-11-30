<p align="center">
  <img src="panel/static/icon.svg" alt="penpot-git" width="96">
</p>

<h1 align="center">penpot-git</h1>

<h3 align="center">Keeps your Penpot designs in a Git repository.</h3>

<p align="center">
  <a href="docs/install.md"><b>Install</b></a> ·
  <a href="docs/configuration.md"><b>Configuration</b></a> ·
  <a href="docs/restore.md"><b>Restore</b></a> ·
  <a href="docs/security.md"><b>Security</b></a> ·
  <a href="CONTRIBUTING.md"><b>Contributing</b></a>
</p>

<br>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/screenshots/panel-dark.png">
    <img src=".github/screenshots/panel-light.png" alt="The panel after a commit, with the result, a message field, a Commit now button and earlier commits" width="100%">
  </picture>
</p>

## What is penpot-git?

A small service that exports every Penpot file you can edit, commits what changed and pushes it. It runs on a schedule, or when you press a button in its Penpot plugin panel.

It holds designs only. For accounts, teams, comments and fonts as well, use [penpot-backup](https://github.com/mpge/penpot-backup).

> [!NOTE]
> This is new. It is written against the Penpot 2.19 source and tested with a stand-in for Penpot's API, and has not yet been tested against a live Penpot server.

<table>
<tr>
<td width="50%" valign="middle">

### See what changed

Each design becomes a folder of formatted JSON with one file per shape. A commit shows which shapes changed and how.

[Repository layout](docs/configuration.md#repository-layout)

</td>
<td width="50%">

```diff
 {
   "fills": [
     {
-      "fillColor": "#1E40AF",
+      "fillColor": "#1D4ED8",
       "fillOpacity": 1
     }
   ],
```

</td>
</tr>
<tr>
<td width="50%">

```bash
git checkout 6678ff7
penpot-git pack \
  designs/team/project/name--id \
  restored.penpot
```

</td>
<td width="50%" valign="middle">

### Go back to any version

Rebuild a `.penpot` file from any commit and import it into Penpot. It is added as a new file, so nothing is replaced.

[Restore a design](docs/restore.md)

</td>
</tr>
<tr>
<td width="50%" valign="middle">

### Commit from Penpot, or on a schedule

Open the panel inside Penpot, say what changed and press a button. It also runs daily or at an interval. If you don't want the panel, run one sync from the command line.

[Install](docs/install.md)

</td>
<td width="50%">

```bash
penpot-git sync "Use the new brand blue"
```

```text
4 files, commit 6c5afef, pushed
```

</td>
</tr>
</table>

## Features

<table>
<tr>
<td width="33%" valign="top">

**Designs**
- Every project the token's owner can edit
- Shared libraries included
- Images kept as they are
- Files deleted in Penpot leave the next commit and stay in history

</td>
<td width="33%" valign="top">

**Git**
- HTTPS token or SSH key
- Never force pushes
- Keeps other people's commits
- Only writes `designs/`
- Works without a remote

</td>
<td width="33%" valign="top">

**Safe runs**
- A failed export keeps the last version
- Stops if Penpot lists no files
- Pushes commits left by a failed push
- One run at a time, stopped if it hangs

</td>
</tr>
<tr>
<td width="33%" valign="top">

**Panel**
- Penpot plugin with no Penpot permissions
- Commit now, with a message
- Last result and next run
- Latest 30 commits
- Light and dark

</td>
<td width="33%" valign="top">

**Security**
- Secrets read from files only
- Penpot token sent only to your Penpot
- Blocks password guessing
- Checks SSH host keys
- Rejects unsafe archives

</td>
<td width="33%" valign="top">

**Running it**
- One Go program that uses your Git
- Docker image that runs as a normal user
- Read-only container
- Daily time or interval

</td>
</tr>
</table>

## Built with

<p>
  <img src="https://img.shields.io/badge/Go-00ADD8?style=for-the-badge&logo=go&logoColor=white" alt="Go">
  <img src="https://img.shields.io/badge/Git-F05032?style=for-the-badge&logo=git&logoColor=white" alt="Git">
  <img src="https://img.shields.io/badge/Docker-2496ED?style=for-the-badge&logo=docker&logoColor=white" alt="Docker">
</p>

## Quick start

Requires Docker, Penpot 2.12 or newer with access tokens enabled, and a private Git repository. Follow [Install](docs/install.md) for the secrets and addresses, then:

```bash
git clone https://github.com/mpge/penpot-git
cd penpot-git
docker compose up -d --build
```

Serve port 8090 over HTTPS on its own subdomain, and add `https://your-subdomain/manifest.json` in Penpot's plugin manager.

## Learn more

| | |
| --- | --- |
| **Set up** | [Install](docs/install.md) · [Configuration](docs/configuration.md) |
| **Use** | [Restore a design](docs/restore.md) · [Security](docs/security.md) |
| **Work on it** | [Contributing](CONTRIBUTING.md) |

penpot-git is not affiliated with Penpot.

## License

penpot-git is open-source software licensed under the [MIT license](LICENSE).
