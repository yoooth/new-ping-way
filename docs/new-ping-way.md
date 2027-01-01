# New Ping Way: multi-ISP topology monitoring

This fork keeps Pingway's original targets, charts, speed tests and kiosk intact.
It adds a separate **Topology** view at `/topology`, backed by `GET /api/topology`.
The feature is optional; without `TOPOLOGY_FILE` the original application works as before.

## Configure

Copy `topology-config/example.json` to `topology-config/home-topology.local.json` if the latter does not exist.
The public example uses documentation IP addresses and disabled network probes; substitute your own values locally. Keep the file private. Each check requires a unique ID; nodes aggregate checks; paths order stages from gateway toward Internet. Group paths by ISP using `group`; `via` describes the intended route, not a traceroute. The optional physical chain references node IDs with branches for endpoint devices.

- ICMP: set `sourceIP`, `target`, and `expectedGateway` for routed probes. Omit or use null for **on-link** destinations. Enable only when these values are known.
- SNMP: use management IP as `target`, appropriate local `sourceIP`, `ifIndex` of the local transmitting SFP port, matching route, and a read-only SNMPv2c community in the environment named by `communityEnv`. Confirm support on your actual device/firmware. Identify ifIndex via authorized SNMP walk of IF-MIB::ifName / ifDescr; it is not necessarily the physical port number. Restrict SNMP to the monitoring host. This version does not support SNMPv3.
- Set `confirmed: true` only when the path's gateway and checks are configured. Runtime route validation still occurs before and after every probe.
- Set `intervalMs` (default 5000) and `maxAgeMs` (at least interval + 7000). Disabled, stale, ambiguous or inaccessible probes appear Unknown.
- Two Internet anchors per path distinguish a single unreachable destination (Degraded) from both failing (Down when upstream evidence is available). An Internet response is stronger evidence than a nonresponding intermediate ICMP gateway.
- Physical port Up/Down is direct SNMP ifOperStatus evidence, not inferred from ping. Unreachability of a switch means its downstream physical link state may be Unknown.
- Positive ICMP reachability doesn't prove a particular physical fiber or a particular upstream NAT path. The app verifies the selected Linux source and next hop; if a router changes its own upstream egress, only independent WAN probes and additional router telemetry can distinguish it.

## Linux policy routing (manual, existing network remains unchanged)

Source IP binding alone does **not** force a distinct ISP. On the monitor, use route lookup:

```sh
ip -4 addr
ip -4 rule show
ip -4 route show table all
python3 scripts/check-topology-routes.py topology-config/home-topology.local.json
```

For a remote ISP path, configure a dedicated Linux routing table for each source with the corresponding on-link subnet and next hop. Example (documentation-address values, review existing table IDs and priorities before any changes):

```sh
# Template ONLY. Replace values and interface with actual settings first.
sudo ip route replace 198.51.100.0/24 dev eth0.12 src 198.51.100.10 table 112
sudo ip route replace default via 198.51.100.1 dev eth0.12 table 112
sudo ip rule add priority 10112 from 198.51.100.10/32 lookup 112
ip -j -4 route get 1.1.1.1 from 198.51.100.10
```

Preserve the main default route. Repeat for every source needing dedicated routing and make settings persistent using the platform's existing network manager (NetworkManager, systemd-networkd, etc.). Review reverse-path filtering on multihomed Linux; strict filtering may reject valid replies over non-default routes. Do not disable filtering globally without understanding the impact.

## Docker on Raspberry Pi

Requires Docker Compose v2 with optional env file support, Linux and host networking (not Docker Desktop bridge mode).
Use the fork's compose file, not the upstream install script, to avoid replacing the fork with an upstream image.

```sh
mkdir -p data
sudo chown 65532:65532 data
# Create topology-config/home-topology.local.json and configure it first.
docker compose -f docker-compose.topology.yml up -d --build
docker compose -f docker-compose.topology.yml logs -f
```

Open `http://<monitor-ip>:8080/topology`. The API has the same access controls as Pingway; keep it on a trusted LAN or behind your authenticated reverse proxy. Do not expose it to the public Internet.

## Native ARM64 binary

Build using Go 1.25.5 and Node 22:

```sh
(cd frontend && npm ci && npm run build)
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath \
  -ldflags="-s -w -X main.version=0.2.0-new.1" -o build/new-ping-way-linux-arm64 ./cmd/pingway
```

On a 64-bit Raspberry Pi OS or Ubuntu, install `iproute2` and `iputils-ping`.
Copy the binary and your private JSON to the Pi. Run as a user with permission to send ICMP; configure the host's ping group/capabilities appropriately if needed.

```sh
mkdir -p data
TOPOLOGY_FILE="$PWD/home-topology.local.json" DATA_DIR="$PWD/data" TZ=Asia/Bangkok ./new-ping-way-linux-arm64
```

Use an existing data directory only after backing it up; avoid running two instances on the same port or database. No network configuration is changed by New Ping Way or the route-audit script.

## MVP boundaries

Topology polling is independent of the legacy dashboard. Each check maintains its latest observation and a rolling five-minute in-memory ICMP loss/RTT summary. Long-term topology history, configuration UI, per-ISP speed tests and automatic failover are not implemented. The original history and settings remain available. The Linux probes must be verified on the target host; running the app on macOS deliberately returns Unknown for network probes.
