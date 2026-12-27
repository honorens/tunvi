# Something is wrong

```text
  The setup stopped          The setup finished, but
  with a message             the VPN does not connect
         │                              │
         ▼                              ▼
  Find it in the table       1. Is “Almost there” shown?  ──▶ open ports 80 and 443
  and try again.             2. Is the app on the list?   ──▶ clients.md
  Repeating is safe.         3. Is the clock correct?     ──▶ set it to automatic
```

<img src="images/screens/problem-phone.png" alt="The app explains a problem" width="220" align="right">

| Message | What to do |
|---|---|
| Cannot reach … | Check the address. A new server needs a minute to start. |
| The server did not let us in | Check user name and password. Some providers use `ubuntu` or `debian` instead of `root` (**More options**). |
| … needs a password for administrator rights | Enter the password of that user, or log in as `root`. |
| … does not exist yet / points to … | Fix the [DNS record](install.md#your-own-domain) and wait a few minutes. |
| Port … is already in use | Do not stop other services. Choose [proxy mode](advanced.md#behind-an-existing-web-server). |
| The shared proxy is not ready … | Run `tunvi check -domain vpn.example.com my-vps`. Check the Caddy directory bind, network, live vs disk configuration, existing wildcard sites, and exact managed file contents. |
| … is not a complete managed tunvi installation | The directory is not safe to adopt or delete. Inspect it and back it up; do not manufacture an ownership marker. |
| OpenSSH could not complete the connection | Try `ssh -o BatchMode=yes -o StrictHostKeyChecking=yes my-vps true`. Check the alias, verified host key, SSH agent and sudo policy. |
| No certificate for … yet | Open ports **80** and **443** in the firewall of the hosting provider. The certificate then arrives by itself. |
| Your server works, but it cannot be reached | The same: open ports **80** and **443**. |
| This server is already set up for … | Turn on **Replace the existing setup**. Old links stop working. |
| This is not the same server as last time | Only expected after a reinstallation. Remove its line from the [known hosts file](#known-hosts-file). |

<br clear="right">

## Known hosts file

| System | File |
|---|---|
| Windows | `%AppData%\tunvi\known_hosts` |
| macOS | `~/Library/Application Support/tunvi/known_hosts` |
| Linux | `~/.config/tunvi/known_hosts` |
| Android | clear the data of the app |

On computers `~/.ssh/known_hosts` is respected too.

## Still stuck

Press **Show technical details → Copy the details** and
[open an issue](https://github.com/honorens/tunvi/issues/new). Check the text first and remove
addresses that you want to keep private. Logs on the server:

```sh
sudo sh -c 'cd /opt/tunvi && docker compose logs --tail 50'
```
