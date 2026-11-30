# Restore a design

1. Check out the commit you want.
2. Find the folder in `designs/penpot-git.json`.
3. Rebuild the file:

    ```bash
    penpot-git pack designs/team/project/name--id restored.penpot
    ```

4. In Penpot, choose **Import a file** and pick `restored.penpot`. It is added as a new file.

Git holds designs only. It does not hold accounts, teams, comments, uploaded fonts or Penpot's own version history. Back up the Penpot server for those.
