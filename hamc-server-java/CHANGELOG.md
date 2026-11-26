## next

## 1.8.2

- New: restart only the Minecraft server from outside the web UI. Create the file `hamc-restart` in the server folder (`/data`, on the Samba share `addon_configs/<slug>/hamc-restart`) and stop the server (e.g. RCON `stop`): it starts again right away and the add-on keeps running. Lets scripts deploy a new mod version and restart only the server.

## 1.8.1

- Fix: stopping or restarting the add-on in Home Assistant now shuts the Minecraft server down cleanly (world is saved). Before, the stop signal never reached the server and Home Assistant killed it after the grace period. The server is now started in the background so the entrypoint can forward the signal.
- The time Home Assistant waits for the add-on to stop is raised to 120 seconds (`timeout`), so large worlds have time to save.

## 1.8.0

- New: "Server starten" button in the web UI. If the Minecraft server is stopped (by the console command `stop`, by the new "Stoppen" button or after a crash), the add-on now stays running and the web UI shows its state ("Gestoppt") and a start button. New "Stoppen" and "Neu starten" buttons for a running server (they need RCON).
- If the server ends with an error code, it is shown in the overview. The reason is in the add-on log in Home Assistant.
- Stopping the add-on in Home Assistant works as before and shuts the server down cleanly.

## 1.7.0

- New: "Mods" tab (called "Plugins" or "Mods & Plugins" depending on the server type). Lists everything in `mods`/`plugins` with name and version read from the jar, switch mods on/off (renames to `.jar.disabled`), delete, upload jars, search and install from Modrinth including required dependencies, and check for / apply updates. Works for Fabric, Quilt, Forge, NeoForge and Paper/Spigot/Bukkit; Vanilla shows a hint instead.
- Only the official Modrinth API and CDN are used. All downloads are verified by checksum. Client-only mods are marked and cannot be installed from the search.

## 1.6.1

- After uploading a `.mrpack` file the install dialog opens automatically.

## 1.6.0

- New: Modrinth modpacks (`.mrpack`). Upload the file (or load it from a URL) in the Files tab and click "Modpack installieren". The add-on downloads all server mods, checks their checksums, applies the pack's config files and can set `TYPE` and `VERSION` for you. Client-only mods are skipped. Downloads are only allowed from the hosts the .mrpack specification permits (Modrinth CDN, GitHub, GitLab).
- Added `NEOFORGE` to the selectable server types.

## 1.5.1

- Fix: RCON connections were closed by the server at random ("RCON nicht erreichbar: EOF"), so TPS/MSPT, console input and whitelist changes did not work. The RCON client now sends its packets one at a time, as the Minecraft server expects. TPS detection is also retried sooner after a connection error.

## 1.5.0

- New: web UI in the Home Assistant sidebar ("Minecraft"), independent of the server type (Vanilla, Paper, Forge, Fabric, ...):
  - Overview: online state, players, tick time (MSPT) / TPS, add-on CPU and RAM, free disk space and history graphs.
  - Console: live server log and command input (via RCON).
  - Whitelist: add/remove players, switch on/off. Changes are written back into the `WHITELIST` option of the add-on.
  - Files: browse the server folder, upload and download files, download worlds/folders as ZIP, edit text files, unzip, rename, delete, load files from a URL.
- New: Home Assistant entities via MQTT discovery (device "HAMC Minecraft Server"): online, players, max players, latency, TPS, MSPT, add-on CPU/RAM, free disk space, whitelist, version, MOTD. New options `MQTT_ENABLED`, `MQTT_HOST`, `MQTT_PORT`, `MQTT_USER`, `MQTT_PASSWORD` (by default the broker is found automatically).
- If `RCON_PASSWORD` is empty, a random password is now generated and stored, so RCON is never open without a password.

## 1.4.0

- New: optional playit.gg tunnel. Set `PLAYIT_ENABLED` to true and paste your agent secret into `PLAYIT_SECRET` to make the server reachable without port forwarding (useful behind CGNAT / DS-Lite). The agent is pinned to playit v1.2.0 and disabled by default.

## 1.3.0

- Fix: the server did not start with recent Minecraft versions (`UnsupportedClassVersionError`, class file version 69). The base image now uses the explicit tag `itzg/minecraft-server:java25` (Java 25, required by Minecraft 26.1 and newer) instead of `latest`. The new tag also forces a fresh pull of the base image instead of reusing an outdated local copy.
- Dropped armv7: the Java 21/25 images required by current Minecraft versions are only published for amd64 and arm64.

## 1.2.0

- Exposed the RCON port (25575) for remote console access. Ensure to set a strong `RCON_PASSWORD` in the configuration to use this feature.
- Mount the data folder to `/addon_config` for easier access to configuration & world files by @meritw
- Fix the Gamemode option not working by renaming it to Mode

## 1.1.1

- Add ability to select server type by @joelhaasnoot

## 1.1.0

- Fixed HAOS option loading

## 1.0.0

- Initial release
