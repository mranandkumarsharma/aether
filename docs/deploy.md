# Running Aether for several people

Aether runs on macOS only: it uses the Keychain, the Trash, and Mac
notifications. So it is not put on a cloud server; it runs on a Mac that
stays on, and others reach that Mac's page over HTTPS. Everything below is
free.

## 1. Keep the Mac on

In System Settings, under Energy (or Battery, then Options), turn on
"Prevent automatic sleeping when the display is off" and "Start up
automatically after a power failure".

## 2. Run Aether in the background

```bash
./bin/aether service install     # runs now, and at every login; starts again if it stops
./bin/aether service status
./bin/aether service uninstall
```

`-print` shows the service file without installing it. The service is a
LaunchAgent in `~/Library/LaunchAgents/com.aether.daemon.plist`, with logs in
`~/Library/Logs/Aether/aetherd.log`. It runs while you are logged in, which
is also what lets it read your model keys from the Keychain. It takes
`AETHER_HOME`, `AETHER_ADDR`, `AETHER_PUBLIC_URL`, `AETHER_TLS_*`, and `PATH`
from the shell you install it from; install it again after changing them.

## 3. Give the page an HTTPS address: Tailscale (recommended)

Tailscale puts your devices on a private network. Only devices you let in
can reach the Mac, so the sign-in page is never open to the internet, and no
port is opened on your router.

1. Install Tailscale on the Mac and sign in.
2. Serve Aether's page over HTTPS to your tailnet, in the background:

   ```bash
   tailscale serve --bg 7878
   ```

   Serve needs HTTPS certificates turned on for your tailnet; the first time,
   the command offers to turn them on. It prints the address, such as
   `https://my-mac.example.ts.net`. `tailscale serve status` shows it again.
3. Tell Aether that address, and restart it:

   ```bash
   AETHER_PUBLIC_URL=https://my-mac.example.ts.net ./bin/aether service install
   ```

4. Each person installs Tailscale and joins your tailnet (or you share the
   Mac with their Tailscale account), then opens
   `https://my-mac.example.ts.net/ui/` and signs in.

Aether keeps listening only on `127.0.0.1`; Tailscale Serve, on the same
Mac, passes requests to it. Serve tells Aether which Tailscale user sent each
request (`Tailscale-User-Login`, which Serve removes from anything a visitor
sends), and Aether uses it to slow down password guessing per person.

## 4. Accounts

-   To sign in as the owner from another computer, set a password on the
    Account page (on this Mac, `aether ui` still signs you in without one).
-   Add each person with `./bin/aether user add NAME` (or on the Users page).
    Make admins only of people you trust with this Mac: an admin's agents
    may use any folder, command, and MCP server.
-   For a member, choose on the Users page what their agents may reach:
    folders to read or change, web sites, commands, notifications. Their
    runs, agents, and workflows are theirs alone.

## Other ways in

-   **Cloudflare Tunnel**, for people who cannot join your tailnet: run
    `cloudflared` on the Mac with a tunnel to `http://127.0.0.1:7878`, set
    `AETHER_PUBLIC_URL` to the tunnel's address, and put Cloudflare Access in
    front of it so that only the people you list reach the sign-in page. It
    needs a domain on Cloudflare. Aether reads the visitor's address from
    `X-Forwarded-For`, which the tunnel adds.
-   **Aether serving HTTPS itself**, with a certificate you have for a name:

    ```bash
    AETHER_ADDR=0.0.0.0:8443 \
    AETHER_TLS_CERT=/path/cert.pem AETHER_TLS_KEY=/path/key.pem \
    AETHER_PUBLIC_URL=https://aether.example.com:8443 ./bin/aetherd
    ```

    Aether refuses to listen beyond this Mac unless all three are set, and
    answers only to that name.
-   Do not forward a router port to plain HTTP, and do not set
    `AETHER_ADDR` to a network address without HTTPS: Aether will not start.

## What protects it

-   Passwords are kept only as PBKDF2 hashes. A wrong name or password gets
    the same answer; repeated guesses wait longer, up to 15 minutes, per name
    and per person.
-   The page answers only at this Mac's loopback address and at
    `AETHER_PUBLIC_URL`, and only to pages of its own address, so another
    site cannot use a visitor's session or reach the page by another name.
    Reached from elsewhere, it is HTTPS only (HSTS).
-   Each account's data is its own; members' agents reach only what admins
    grant, checked at every tool call.
-   Agents' commands run in a macOS sandbox: they change files only in their
    own folder, cannot read Aether's data or stored keys, and reach no other
    computer.
-   Admins can read an audit log of sign-ins, account and access changes,
    approvals and every tool call, and check that no entry was altered.
-   The command line and the Python SDK work only on this Mac, through a
    socket that only your Mac account can open.
