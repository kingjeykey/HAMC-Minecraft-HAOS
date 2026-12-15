# HAMC Server (Java)

This add-on allows for hosting a Minecraft Java server using Home Assistant. Based on the Minecraft server docker by [itzg](https://github.com/itzg/docker-minecraft-server).

## Configuration

All configuration is done using the add-on options. It allows for setting the environment variables found [here](https://github.com/itzg/docker-minecraft-server).

To access the Minecraft server from outside your network, forward port 25565 (TCP) on your router. Then connect using:

```
<your_ip>:25565
```

## References

* Thanks to [alexbelgium](https://github.com/alexbelgium/hassio-addons) for the add-on template.
* Thanks to [itzg](https://github.com/itzg/docker-minecraft-server) for the docker image.
* Original add-on by [williamcorsel](https://github.com/williamcorsel/hassio-addons), now maintained by [kingjeykey](https://github.com/kingjeykey/HAMC-Minecraft-HAOS).

## Java version

The Java version is set by the base image tag in `build.yaml` (amd64/aarch64: Java 25). Minecraft 26.1 and newer needs Java 25, 1.20.5 to 1.21.x needs Java 21, 1.18 to 1.20.4 needs Java 17. Older versions also run on Java 25, but some mods require an older Java.

When Home Assistant stops or restarts the add-on, the server is stopped first and the world is saved. Home Assistant waits up to 120 seconds for this.

## Web UI (sidebar "Minecraft")

After starting the add-on a **Minecraft** entry appears in the Home Assistant sidebar (or use *Open Web UI*). It works with every server type.

| Tab | What it does |
| --- | --- |
| Overview | Online state, players, tick time (MSPT) or TPS, CPU/RAM of the add-on, free disk space, history graphs. Buttons to start, stop and restart the server |
| Console | Live server log and command input |
| Whitelist | Add/remove players and switch the whitelist on/off. Changes are also written into the `WHITELIST` option |
| Mods / Plugins | List with name and version, switch on/off, delete, upload, search and install from Modrinth (with required dependencies), check and apply updates |
| Files | Browse the server folder, upload plugins/mods, download files or whole worlds as ZIP, edit text files, unzip, rename, delete, load a file from a URL, install Modrinth modpacks (`.mrpack`) |

Notes:

- The Mods tab needs `TYPE` set to a mod or plugin server (Fabric, Quilt, Forge, NeoForge, Paper, Spigot, Bukkit). It searches for your Minecraft version and loader; you can change the version in the search. Installed files are matched with Modrinth by checksum, so files from other sources are listed but not checked for updates.
- Modpacks: upload a `.mrpack` (or load it by URL) and click **Modpack installieren**. The add-on downloads the server mods, verifies checksums, applies the config files and can set `TYPE`/`VERSION`. Restart the add-on afterwards. Existing mods are kept.
- Console input, TPS values and whitelist changes use RCON. The add-on generates an RCON password automatically if `RCON_PASSWORD` is empty. TPS/MSPT are read with the commands the server offers (`tick query`, `tps`, `mspt`, `forge tps`, ...). If a server type has none of them, the values show as unavailable.
- Large uploads through the Home Assistant frontend can be slow. For big files use **Von Adresse laden** (the server downloads the file itself) or the Samba/SSH add-on.
- Changes to `server.properties` are overwritten by the add-on options on every start. Use the options for settings that exist there.
- Port 25575 (RCON) is only needed for external tools. The web UI does not need it, so you can disable it under *Network* in the add-on.

## Additional servers

The add-on can host up to five more servers next to the main server, for example to try out mods. Click **Neuer Server** at the top of the web UI, choose type, version and memory, then start the server there.

| | Main server | Additional servers |
| --- | --- | --- |
| Settings | Add-on configuration | *Einstellungen* in the web UI |
| Folder | server folder | `hamc-servers/<id>` in the server folder |
| Port | 25565 | 25566 to 25570, shown in the web UI |
| Start | with the add-on | by hand, or with the add-on if enabled |

- If you have changed the ports of the add-on under *Network* before, enter the new ports there once.
- All servers share the memory of your computer. The web UI warns if there is not enough left for a start. If memory runs out anyway, the system ends additional servers before the main server.
- The output of an additional server, including its installation, is in the *Konsole* tab and in `hamc-start.log` in its folder.
- The MQTT entities and the playit.gg instructions below are for the main server.
- Additional servers are part of the add-on backup in Home Assistant and make it larger.

## Home Assistant entities (MQTT)

With the Mosquitto broker add-on and the MQTT integration, the device **HAMC Minecraft Server** is created automatically with these entities: online, players online/max, latency, TPS, MSPT (average and 95th percentile), add-on CPU, RAM, free disk space, whitelist (active, entries), version and MOTD. Without Mosquitto, enter your broker in `MQTT_HOST`, `MQTT_PORT`, `MQTT_USER` and `MQTT_PASSWORD`. Set `MQTT_ENABLED` to `false` to switch it off.

## Tunnel without port forwarding (playit.gg)

If your provider uses CGNAT / DS-Lite, port forwarding does not work. The add-on can start a playit.gg agent instead:

1. Create a free account on https://playit.gg and generate an agent secret key (Docker setup).
2. In the add-on configuration set `PLAYIT_ENABLED` to `true` and paste the key into `PLAYIT_SECRET`.
3. On playit.gg create a tunnel of type *Minecraft Java* for this agent with local address `127.0.0.1` and port `25565`.
4. Start the add-on and share the address that playit.gg shows you with your players.

The server is then reachable from the internet. Use `WHITELIST` and keep `ONLINE_MODE` enabled.
The agent version is pinned in the `Dockerfile` (`PLAYIT_VERSION`) and has to be bumped when playit deprecates it.
