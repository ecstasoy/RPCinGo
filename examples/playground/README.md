# RPCinGo

[Replay a recording](#static-replay), [run a browser experiment](#browser-experiments), or [start a local cluster](#run-locally). For the personal site, use [per-visitor Live sessions](#per-visitor-live-sessions).

Live starts with three independent Go server processes and one discovery client on the
same host. It needs Go 1.25+ and a reachable etcd v3 server. The RPC and HTTP
listeners bind to loopback. Go embeds the dashboard from `web/` at build time.
Restart `go run` after changing those files. No Node.js build is required.

## Run locally

If there is no local etcd, start one in a separate terminal with a fresh data
directory. Keep it running while using the playground.

```sh
etcd --data-dir "$(mktemp -d)"
```

From the repository root, run the following command with ports 8090 and 18081–18083 free. At size N, the demo needs N consecutive loopback ports starting at 18081 (through 18180 for 100 nodes).

```sh
go run ./examples/playground
```

The default endpoint is `localhost:2379`. To use another test registry, set
`ETCD_ENDPOINTS` to a comma-separated list of endpoints. Each run uses a new
`/rpcingo/playground/<run>/` prefix and each server owns a separate 5-second
lease. Inspect registrations with `etcdctl get /rpcingo/playground/ --prefix`
when using the default local registry.

After all three endpoints register, the client issues 60 sequential
`Playground.Ping` calls over TCP. It verifies that each rotation contains
A, B and C in the same order. The first node can vary.

```text
Playground.Ping: 60/60 successful, rotation [B C A], counts map[A:20 B:20 C:20]
RPCinGo: http://127.0.0.1:8090/
traffic started (20 calls/s target). start / pause, kill / restart B, inject / clear server errors, Ctrl+C to stop
```

## Capture real experiments

Run this from a Git checkout with the same test etcd as above. Live can stay
open. Capture starts its own TCP processes on loopback ports starting at 18181,
uses a fresh `/rpcingo/capture/<run>/` prefix per scenario and opens no HTTP
listener. Run one capture at a time. Choose a new file in an existing directory.

```sh
go run ./examples/playground -capture "examples/playground/recordings/local-$(date +%s).json"
```

The default is a three-node recording (v2). For the full public replay (v3),
reserve ports 18181–18280 and allow several minutes:

```sh
go run ./examples/playground -capture /tmp/rpc-showcase.json -all-sizes
```

| Nodes | Calls per policy | Distinct keys | Weighted rotation |
| --- | --- | --- | --- |
| 3 | 90 | 30 | 3, 2, 1 |
| 10 | 120 | 40 | repeat 3, 2, 1 three times, then 2 |
| 30 | 180 | 60 | repeat 3, 2, 1 ten times |
| 100 | 600 | 200 | repeat 3, 2, 1 thirty-three times, then 2 |

Each of the 24 experiments has a fresh cluster, client and breaker. Each attempt
has a 70-second deadline. Capture servers keep idle connections open for
that interval to allow for sparse key traffic and breaker cooldown. The
client still times out each call after 500 ms. Startup verification calls are excluded. The hash
experiment retries with fresh instances if no key lands on B. Within each
size the policies use equal prefixes and the failure scenarios run separately.
The file is published only after all requested scenarios and deregistration checks
succeed. Existing files are never overwritten. On Ctrl+C, allow up to eight
seconds for the killed node's lease to expire after process shutdown. A failed
registry check returns an error. The console is for local diagnostics only.

| Scenario | Target | Evidence required (three-node example) |
| --- | --- | --- |
| `baseline` | 30 calls/s | 90 consecutive successes, 30 per node in a repeating rotation |
| `failover` | 20 calls/s | B exits, a call to B fails, both etcd and the client omit B, then a restarted B replies after the cluster stabilizes |
| `breaker` | 20 calls/s | Server errors open the breaker, a call is rejected locally, the fault is cleared, two probes succeed and the breaker stays closed |
| `random` | 30 calls/s | 90 independent random picks, with no quota per node |
| `weighted` | 30 calls/s | 90 successful calls, 45 to A, 30 to B and 15 to C |
| `hash` | 30 calls/s | Three rounds of 30 fixed keys, then B exits and the same 30 keys are sent to A and C |

### Recording formats v2 and v3

- Version 3 adds a `size` to each scenario and manifest entry. The three-node
  paths are unchanged. Other files carry the size, e.g. `data/hash-100.json`.

- The root contains `version`, `method`, rolling traffic `windowSeconds`, UTC
  `recordedAt`, `revision`, `revisionSource`, `modified` and `scenarios`.
  The revision is taken from Go build metadata when available. Otherwise the
  capture reads the source checkout's Git HEAD and status. A checkout stamp
  cannot verify a prebuilt binary. A modified run is for local review only.
- Each scenario has a name, algorithm, target rate and chronological `frames`.
  One frame is saved per completed attempt, under the same lock as the call.
  No SSE samples are used. Every time ending in `Us` is a microsecond offset
  from the scenario start. The startup membership is the initial observation at zero.
- `frame.call.number` starts at 1 per scenario. `startUs` and `micros` give
  the start and measured client duration. Transport IDs are connection-local.
  The outcome is `success`, `rpc-error`, `injected-error` or `rejected`.
  Rejections have no request payload, candidate list, destination, wire IDs or reply.
- `frame.atUs` timestamps the post-call state including nodes, traffic, breaker,
  fault and any down node. `events` contains changes since the previous frame.
  Their timestamps mark when changes were applied to the demo. `registryAtUs`
  tracks the last independent registry observation and `pickAtUs` the last
  selection. Polling and Watch may report changes in either order.
- Capture uses only the fixed message `Hello RPCinGo`. The JSON includes
  node labels and reviewed event messages. It excludes network endpoints,
  free-form errors, Live settings, session IDs and filesystem paths.

- Weighted runs record `weights` in node order. The hash run includes the
  sorted virtual positions from the live picker, with instance IDs replaced by
  node labels. Each hash call carries one fixed key (up to `demo-200`)
  and its ring position. While waiting for both registry and picker to omit B,
  the client probes a key on a surviving node. These probes remain visible in
  the timeline. Only the final pass is used for the second mapping.

Run just the capture tests alongside Live with the same test etcd. They verify
the high-rate baseline, sequence and timestamps, both recovery paths, redaction,
file protection and interrupt cleanup.

```sh
go test -race -tags=integration -count=1 -run '^TestCapture' ./examples/playground
```

## Static replay

A completed [recording](#capture-real-experiments) is the only runtime data
input to the exporter. Run from this repository with Go and Git. The destination
must be new. The example below builds a preview under a nested path, using a
local recording from the previous step. Substitute your actual filename.

```sh
root=$(mktemp -d)
scripts/export-playground.sh examples/playground/recordings/local.json "$root/projects/rpcingo/lab"
python3 -m http.server 8189 --bind 127.0.0.1 --directory "$root"
```

Open [the replay](http://127.0.0.1:8189/projects/rpcingo/lab/) with a trailing
slash. Any static HTTP server works. Direct `file://` access can block JSON
requests. The exported site needs no Go process, etcd, SSE, API proxy or CDN.

Choose **集群规模** or open `?nodes=100#compare` to load all four policy runs
for that size. The slider compares equal prefixes of the selected runs.
The 12 most recent picks and the cumulative counts share the same cursor.
Select a policy to inspect that call alongside its implementation. On the
ring, select a key to compare its three original picks with its destination
after B leaves. Both inspections link to the actual calls. Version 1 recordings
remain playable with their original three scenarios and no comparison tab.

The first frame is paused. Choose a scenario and use **播放** to follow the
recorded timing. Scrub the timeline to restore a call, rolling totals, node
state, breaker and events. In failover, breaker and hash runs, select an event
below the timeline to pause on its call. The active stage follows playback
and seeking. Events on the same frame share one button. The hash sequence
follows a key that moved off B, including a migrated key selected on the ring.
Selecting a path step pauses playback and shows its data and Go source.
Only the total client duration was measured.
The guide includes local startup instructions for changing cluster settings.

The export includes:

- `index.html` and `web/` with shared UI assets, fonts and license.
- `mount.mjs` for embedding the replay and `data/en.json` for English labels.
- `data/{baseline,random,weighted,hash,failover,breaker}.json`, loaded on demand.
- `data/sources.json` with reviewed Go functions, paths and first line numbers.
  Only excerpts matching both text and line number at the recorded Git revision
  get GitHub links. Locally changed functions remain readable in preview.
- `manifest.json` with schema version, recording time, revision, modified flag,
  scenario counts and SHA-256 for every other file. On localhost or HTTPS the
  browser checks data against the manifest. Missing source files leave playback
  available. A damaged scenario can be replaced by selecting another one.

### Embedding the replay

The kunhua.sh project pages import the generated module on demand. The host
owns the header, theme switch, language switch and footer. The module renders
in a shadow root and follows the closest ancestor with a `data-theme` attribute.

```js
import { mount } from "./mount.mjs";
const replay = mount(container, { locale: "en" });
await replay.ready;
// On page teardown
replay.unmount();
```

The default language is Chinese. Resources resolve relative to the module
unless `baseURL` specifies a directory URL. The optional
`onNavigate(scenario, call, hash)` callback lets the site preserve the
current scenario, one-based call number and tab when switching languages.
For example, `?scenario=breaker&call=65#monitor` opens call 65 on the cluster
tab. The exact point at which a circuit opens depends on the recording.
The site imports only the required assets using `web/scripts/import-rpcingo.mjs`
in the kunhua.sh repository.

### Release checks

Preview permits a modified checkout. The manifest retains the recording
revision and modified flag for verification.
For a public build, capture from a clean commit available on GitHub and export
from that same checkout. Use an external directory for generated files.

```sh
work=$(mktemp -d)
go run ./examples/playground -capture "$work/run.json"
scripts/export-playground.sh --release "$work/run.json" "$work/lab"
```

Release mode requires matching clean revisions and every source excerpt to
match the commit. It checks the commit using the public GitHub API and fails
closed if verification is unavailable. Neither mode uploads or deploys files.

### Replay checks

```sh
go test -race -run '^Test(ExportSite|RecordingValidation|PlaygroundAssets|SSEReconnect|Control)$' ./examples/playground
# Optional browser check with an existing Chromium executable and the static server above
tools=$(mktemp -d)
npm install --prefix "$tools" playwright-core@1.66.1
NODE_PATH="$tools/node_modules" CHROMIUM_PATH=/path/to/chromium \
  node scripts/test-playground.cjs http://127.0.0.1:8189/projects/rpcingo/lab/
```

The browser check blocks requests outside the static directory, API paths
and non-GET requests. It checks navigation, seeking, step controls, playback,
the mobile layout and missing or corrupt data. Use a recording from the
current revision so the round-robin source link can be verified.
The integration test `TestCaptureExperiments` also exports its fresh recording.

## Live dashboard

Open the [live dashboard](http://127.0.0.1:8090/) in a browser. All tabs and
the terminal control the same cluster. Refreshing the page keeps the experiment
running. Use **使用指南** for the in-page guide.

### Follow one request

Open **请求链路** and click any stage to lock a completed call. **逐步回放**
walks through the code path without resending the request. Use the arrow buttons
to step manually. Select **跟随最新请求** to resume sampling. For a controlled
experiment, pause traffic and click **单发一次** to send a new Ping.

The call number belongs to the playground. The TCP request ID belongs to a
single connection, so IDs can repeat across nodes and after reconnects.
The selected instance, candidate order, transport ID, decoded reply, error
and overall duration come from the call. The arrows and step durations are
illustrative. A timeout leaves the server result unknown. A local rejection
has no request ID or destination.

**源码导览** shows original Go functions and line numbers extracted at startup
from a fixed list of files in the local checkout. Run from source without
`-trimpath` for this view. A standalone binary without its checkout can still
run the experiments. The optional modules in the last group are for reading.

### Customize an experiment

- Open **实验配置** to select round robin, random, weighted round robin or
  consistent hashing. Try weights 3, 2, 1, then inspect **集群监控**. With a
  stable candidate set, the same hash key selects the same node. Different
  keys can map to the same node.
- Set a target of 1–20 calls/s and a message up to 120 characters. Ping
  echoes the message. All local subscribers see the payload, so avoid secrets.
- Enter **1–100** in **节点数** and click **应用** or press Enter. The **−** and
  **+** buttons resize by one. Each node is an independent Go process with its
  own TCP listener and etcd lease. Scale-in gracefully removes the last nodes
  first. Wait for registration, Watch and two healthy seconds between changes.
- Above five nodes, **集群监控** switches to a matrix. Click a cell to inspect
  one node and set **宕机目标**. The IDs run A–Z, AA–AZ, BA–BZ, CA–CV.
  At 20 requests/s a rotation over 100 nodes takes roughly five seconds.
  A cell with zero picks in the last three seconds can still be healthy.
  Crashing a process requires at least one other node to stay up.
- Choose service errors, a 150 ms delay or a 650 ms delay (client timeout
  500 ms). Target all nodes or a single instance. Apply the configuration,
  then click **注入故障**. Only calls routed to a targeted instance are affected.
  Low rates or slow calls may keep the breaker below its minimum sample count.

### Try the default three-node experiment

1. Open **集群监控** and check the three node cards. **进程**, **注册** and **候选** show process,
   etcd and client membership separately. The bars show the share of selections
   in the last three seconds. Animated dots indicate active routes. Use **暂停流量**
   to watch the shares disappear, then **启动流量** to resume.
2. Click **停止节点 B**. Once the registry and client both drop B, A and C
   split the traffic. Click **重启节点 B** and wait for all three to stabilize.
3. Click **注入故障**. Keep it enabled through one five-second cooldown after
   OPEN. Filter the timeline by **熔断状态** to see HALF_OPEN and OPEN even
   when they occur within one frame. Click **清除故障** and watch two successful
   probes restore CLOSED.

The dashboard receives snapshots every 500 ms. A disconnect or two seconds
without a snapshot marks the display stale and disables the controls until a
fresh snapshot arrives. If the server has stopped, run it again to start a
new session. The existing tab reconnects automatically.

## Crash and recover B

With the default settings, the same client keeps calling Ping on a 50 ms ticker.
Only one call runs at a time. Slow calls can lower the actual rate. Every
three seconds the terminal reports successful replies by node, failed calls,
local rejections, the latest etcd poll and the last set of candidates passed
to the load balancer. Wait for two seconds of healthy traffic on all three
nodes before starting either experiment.

1. Type `kill` and press Enter in the playground terminal. The parent kills
   its own B process and waits for it to exit. A and C keep serving requests.
   Calls to B can fail while its lease is still live. Retries are disabled.
   One failed node normally accounts for a third of attempts, below the
   service breaker's 50% threshold.
2. Wait until both `etcd=A,C` and `candidates=A,C`. The discovery client updates
   its cache via Watch. A separate read samples etcd once a second, so its
   log can appear later. A failed read reports `unknown`.
3. Type `restart` and press Enter. A fresh B registers with its own lease.
   Look for the first successful response from B and both lists returning
   to `A,B,C`. Repeat as desired. The client is never recreated.

These two commands only control B. Early restarts are rejected. Repeating
a command with the same target state has no additional effect. Use the page to control any active node. The demo supports one crashed process at a time. Ctrl+C shuts
down the running children. If B is down, its old key expires with its lease.

## Inject service errors and watch recovery

1. With the default settings, enter `inject`. Each admitted Ping carries a JSON fault flag. The selected
   server returns an error identifying itself. All three nodes stay registered.
2. Watch for `OPEN`. The client now rejects calls locally before selecting
   an endpoint. The three-second reports count these as `rejected`, separate
   from `failed` attempts. The last failure rate comes from the breaker's
   two-second window and stays unchanged while it rejects all calls.
3. Leave injection on through one cooldown. The next request enters
   `HALF_OPEN`, fails on a server and returns to `OPEN` in that same call.
   Both transitions appear in the log.
4. Enter `clear`. This only removes the fault flag. After the remaining
   cooldown, two consecutive successful probes return the breaker to
   `CLOSED`. Normal traffic resumes without restarting the client.

The traffic loop wraps Ping in one service-level RPCinGo breaker. Its demo
settings are a two-second window, at least ten attempts, a failure threshold
of 50%, five seconds of cooldown and one probe at a time. The discovery
client's built-in breaker stays disabled to avoid double counting. The
60 startup checks run before the demo window starts. Node crashes and
service error injection are mutually exclusive. Clearing is always allowed.

## HTTP API and SSE

The terminal and all HTTP clients share one session. The API starts after
the 60 startup checks. Traffic starts automatically. Type `pause` or `start`
in the terminal, or use the HTTP controls below. Pausing waits for the current
call to finish. Registration polling and SSE continue during a pause.

| Method | Path | Behavior |
| --- | --- | --- |
| GET | `/api/state` | Read one JSON snapshot |
| GET | `/api/events` | Receive a full snapshot immediately and every 500 ms |
| POST | `/api/traffic` | `{"running":false}` pauses, `true` resumes |
| POST | `/api/nodes/{name}` | `{"running":false}` kills an active A–CV process, `true` restarts it |
| POST | `/api/once` | `{"send":true}` sends one call while paused |
| POST | `/api/scale` | `{"count":100}` resizes directly to a target from 1 through 100 |
| POST | `/api/settings` | Replace the current experiment configuration |
| GET | `/api/sources` | Read the fixed source catalog |
| POST | `/api/fault` | `{"enabled":true}` activates the selected fault, `false` clears them |

Read the current state or follow the stream from a second terminal.
Stop curl with Ctrl+C to disconnect just that subscriber.

```sh
curl -sS http://127.0.0.1:8090/api/state
curl -N http://127.0.0.1:8090/api/events
```

Pause, wait for the three-second window to empty, then resume.

```sh
curl -H 'Content-Type: application/json' -d '{"running":false}' http://127.0.0.1:8090/api/traffic
sleep 3
curl -sS http://127.0.0.1:8090/api/state
curl -H 'Content-Type: application/json' -d '{"running":true}' http://127.0.0.1:8090/api/traffic
```

To set a weighted schedule with a delay on C, submit the complete configuration.
Provide one digit (1–9) per active node in label order. Extra digits up to 100 set future weights. Omitted trailing weights default to one.
An empty `target` applies to all nodes.

```sh
curl -H 'Content-Type: application/json' http://127.0.0.1:8090/api/settings \
  -d '{"algorithm":"weighted-round-robin","rate":12,"weights":"32111","key":"user-42","message":"hello","scenario":"slow","target":"C"}'
```

POST accepts JSON without query parameters. The settings and scale endpoints
accept up to 2048 bytes. Boolean controls accept one field and at most 1024 bytes.
The API checks Host and rejects cross-origin requests.
CLI requests may omit Origin. An accepted command returns HTTP 202 with a
snapshot. A process can still be waiting for registration. Invalid payloads
return 400, disallowed origins or hosts return 403, and conflicting actions
return 409 with a JSON `error` explaining the reason.

### Reading snapshots

- `settings` describes the active experiment. `traces` contains the last
  12 calls in completion order, including rejected calls. Each recorded Pick lists `candidates` as an array in client order. The browser stores
  a bounded history of received samples. `session` changes across server restarts.

- Each SSE message uses a numeric `id` matching `seq`. Use EventSource's
  default `message` handler. Sequence numbers can skip as other readers
  request snapshots. Reconnecting starts with current state. No replay is
  needed. Each subscriber samples independently and blocked writes time out.
- `timestamp`, `registryAt` and `pickAt` are RFC 3339 timestamps. The last
  two identify the latest registry poll and actual selection. During a
  pause or open circuit, `candidate` still reflects the last selection.
- `ready` means startup passed. Use `canInject` for both kinds of failure,
  `canRestart` for the crashed node and `canPause` for traffic. Clearing is always allowed.
- Each item in `nodes` reports process state (`running`), registry membership
  (`registered`, null on poll failure) and client membership (`candidate`).
  `picks`, `success` and `share` cover the last three seconds. Share is a
  fraction of all picks, including failed attempts, or null without picks.
- `traffic.success`, `traffic.failed` and `traffic.rejected` count disjoint
  outcomes by completion time. `attemptsPerSecond` excludes local rejections.
  The rolling window empties naturally when paused. Resuming skips missed ticks.
- `breaker.failureRate` and `breaker.threshold` are fractions. The last
  50 timestamped `events` include short-lived transitions such as a failed
  half-open probe. The event history survives pausing and reconnecting.

## Personal-site integration

The lab uses the IBM Plex fonts bundled under `web/fonts/` (SIL OFL), local
assets, relative API URLs and the same `kunhua-theme` light/dark preference as
kunhua.sh. A same-origin page served under a directory ending in `/` can share
that preference. The header links back to the existing RPCinGo project entry.

The standalone dashboard on 8090 controls a single local cluster. Keep it
on loopback. The site uses a separate listener and session manager.

## Per-visitor Live sessions

Build the site from the kunhua.sh checkout, then run the playground from
the RPCinGo checkout with a test etcd available.

```sh
(cd /path/to/kunhua.sh && RPCINGO_LIVE=1 ./check web)
go run ./examples/playground -live-site /path/to/kunhua.sh/web/out
```

Open [Live](http://127.0.0.1:8199/projects/rpcingo/live/) and start a
cluster. Opening the page alone only checks for an active session. Use a
separate browser profile to try a second cluster. Tabs with the same cookie
share one cluster. Refreshing does not extend its lifetime.

- Each of six slots owns an RPC client, load balancer, breaker, traffic loop,
  private etcd prefix and 1–5 real Go server processes. Each slot has five consecutive
  ports within 19201–19230. Each session starts with three
  servers and 20 Pings/s. The rate is adjustable from 1 to 20.
- An HttpOnly, SameSite=Strict cookie scopes access to `/api/rpcingo/live/`.
  Use GET, POST and DELETE on `session` to inspect, allocate and release.
  The remaining routes follow the [dashboard API](#http-api-and-sse) under
  the Live prefix. A session check returns `capacity.used` and
  `capacity.available`, including for visitors without a cookie. Starting,
  disconnected and closing clusters count until their slot is released.
  Reading these counts neither reserves a slot nor extends the idle timeout.
  Writes require a matching Origin and `X-RPCinGo: live`.
  Each session can have three SSE streams and six control writes per second.
- A cluster expires after ten minutes, even with an open stream. With no
  streams and no further control or data requests, cleanup starts after
  60 seconds. Ending the session waits for the processes to exit before
  returning the slot. Closing the parent also shuts down the children.
- In consistent hash mode, `users` selects a pool of 1–10,000 keys sampled
  with replacement. Zero selects the fixed key. Scaling preserves the pool.
  Use the browser experiment for up to 100 virtual nodes.

For the HTTPS proxy, `-live-api` serves only the Live API. It listens on
`RPCINGO_LIVE_SOCKET` (a Unix socket with mode 0660) when set and on
127.0.0.1:8199 otherwise. It checks Host `kunhua.sh`, requires the HTTPS
origin on writes, and sets Secure cookies. Have the proxy overwrite
`X-Real-IP` with the connecting address. Each address may start three
clusters per minute, with six across the service. There is also a 12/s
per-session limit on non-streaming data reads.

Build the Linux image context on a trusted machine with a patched Go
toolchain. Run these commands from the repository root and transfer only
the generated directory if building the image on another host.

```sh
./scripts/build-live.sh /tmp/rpcingo-live-build
podman build --network=none --pull=never -t localhost/rpcingo-live:current /tmp/rpcingo-live-build
```

The default target is linux/amd64. The scratch image holds the static
executable and the allowlisted Go files used by the source viewer. The
kunhua.sh repository has the rootless Podman units and deployment checks
in `infra/rpcingo`. Live and its dedicated etcd share only an isolated
loopback network. Caddy connects to the socket. CPU, memory and task
limits apply to each container. Visitors share the Live container and have
separate child processes, ports and registration prefixes.

To verify with real processes, stop the 8199 preview's sessions first and run
`go test -race -tags=integration -count=1 -run '^TestLive' ./examples/playground`.
This leaves the standalone dashboard ports untouched.

## Checks

Stop the playground first so the ports are free. Leave etcd running.

```sh
# Verify one run and exit.
go run ./examples/playground -check

# Run three crash/recovery cycles on one discovery client.
go test -race -tags=integration -count=1 -v -run '^TestFailover$' ./examples/playground

# Exercise a failed probe and automatic recovery in a single run.
go test -race -tags=integration -count=1 -v -run '^TestBreakerRecovery$' ./examples/playground

# Run the large process test separately with all 100 ports free.
# Tests one complete 100-node rotation, CV crash/restart and scale-in to one.
PLAYGROUND_LARGE=1 go test -tags=integration -count=1 -run '^TestHundredNodes$' ./examples/playground

# Run regular checks including immediate restart, deregistration and port conflicts.
go test -race -tags=integration -count=1 ./examples/playground
```

Each cycle allows 15 seconds for B to disappear from the client view.
The first 40 calls on A/C must split 20/20 without errors. On restart, the
first 60 calls with all three candidates must split 20/20/20 without errors.
The test allows 10 seconds for recovery including those 60 calls.

### Versioned site package

The reviewed input in `recordings/showcase.json` is a sanitized capture from a
clean, published ancestor. Make the recording from that ancestor and commit
the file afterwards. This keeps the revision in the data independent of the
commit adding the file. Run the release export from the original checkout.

Pushing a `showcase-vX.Y.Z` tag tests the recorded revision, re-exports the
same requests and publishes a sorted JSON file map with its SHA-256 checksum.
The release uses the tagged player UI. Recorded samples and Go excerpts come
from the verified recording revision. A UI update must preserve every scenario
digest, so links to individual calls remain stable.
The site verifies the supplied package digest before importing the embedded
subset. Publishing does not update the site or require a new Gorder run.

## Browser experiments

Explore runs the Go pickers and circuit breaker in one dedicated Web Worker.
The candidate list replaces service discovery. A random success or failure
replaces each admitted network call. Rejections skip the picker. The real
Go clock drives the sliding window and cooldown. Pausing stops requests,
so a probe needs a new request after the cooldown. No etcd server, sockets,
measured latency or RPC backend is involved.

For consistent hashing, choose a fixed affinity key or simulate 1–10,000
users across 1–100 nodes. The browser supplies a random seed for the pool.
Go generates unique keys from that seed and samples one user per call with
replacement. Reusing the seed after a resize retains the same users. The
number of distinct nodes hit can be smaller than the user count because
different keys may share a node.

From the repository root with Go 1.25+ and Node 22+, build a new directory
outside the checkout. The last output line is the manifest SHA-256.

```sh
go test -race ./examples/playground/... ./pkg/loadbalancer ./pkg/circuitbreaker
env -i PATH="$PATH" HOME="$HOME" GOOS=js GOARCH=wasm go test \
  -exec "$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./examples/playground/explore
out="$(mktemp -d)/explore"
node scripts/build-explore.mjs "$out"
```

The script pairs the module with the compiler's own `wasm_exec.js`, the Go
license, the worker and the Go files shown by the source viewer. It does
not change the recorded showcase. In the kunhua.sh checkout run
`node web/scripts/import-explore.mjs "$out" "$MANIFEST_SHA256"` using that
digest, followed by `./check web`. Serve `web/out` from an HTTP origin and
open `/projects/rpcingo/explore/`. Run `node web/scripts/check-explore.cjs
http://127.0.0.1:8000` against a preview on port 8000 with Playwright Core
and Chromium installed.
