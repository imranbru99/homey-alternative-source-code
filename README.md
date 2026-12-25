<p align="center"><img src="web/static/icon.svg" width="72" alt="Switchplate logo"></p>
<h1 align="center">Switchplate: Homey alternative in Go</h1>
<p align="center">A self-hosted home hub built around flows, and every flow can be tried on yesterday before you switch it on.<br>Full source code: public site, home panel, team roles, billing, support desk, admin and a bridge for real devices.</p>

![A flow tried on a recorded day in Switchplate](docs/screenshots/try.jpg)

## What it does

You build flows from cards: **when** something happens, **and** conditions hold, **then** do something. Before a flow touches a lamp, you let it meet a day your home has already recorded.

- **Trial on a real day**: see minute by minute what a flow would have done, next to what happened, alone or together with the other flows
- **Board** with otherwise, wait, wait until, decide, repeat and variables, and a plain-language reading beside the cards
- **Why**: follow every change back to the card, the flow and its version, the sensor that started it or the person who pressed the switch
- **Conflicts**: finds flows that fight over a device, circles, flows that can never do anything and cards whose device is gone
- **Sensitive devices**: a manager permits each flow to move each lock, alarm, garage door or heater, and they never act on old events
- **Limits against runaway flows**: long chains are cut, and a flow that starts 30 times in a minute is paused and reported
- **Power cut**: waits go on where they were, and each flow says whether it makes up once for a missed start
- **Heating** with two limits, so the relay does not click all night
- **Energy**: use and cost by the hour, tariff by time and weekday, cheap hours as a card, months compared
- **Presence by consent**: nobody, only "somebody is home", or by name; each person decides alone
- **Guest links** with an end date and only the devices you choose
- **Versions** you can go back to, and flows shared as a file with empty places instead of your devices
- **Sun and clock**: sunrise and sunset are calculated on the server, also for polar day and night, and flows keep their time when the clocks change

A simulated home with 18 virtual devices is included, so you can try all of it without hardware.

## Screenshots

| The home | Why did this happen? |
| --- | --- |
| ![The home with switches, mode and timeline](docs/screenshots/dashboard.jpg) | ![The chain of reasons behind a change](docs/screenshots/why.jpg) |

| Board with cards | A flow |
| --- | --- |
| ![Building a flow from cards](docs/screenshots/board.jpg) | ![A flow with its runs](docs/screenshots/flow.jpg) |

| Energy | Conflicts |
| --- | --- |
| ![Energy by the hour](docs/screenshots/energy.jpg) | ![Two flows that fight over a lamp](docs/screenshots/clashes.jpg) |

| Public site | On a phone |
| --- | --- |
| ![Home page](docs/screenshots/home.jpg) | <img src="docs/screenshots/mobile.jpg" width="260" alt="The home on a phone"> |

| Billing | Administration |
| --- | --- |
| ![Plans and usage](docs/screenshots/billing.jpg) | ![Administration](docs/screenshots/admin.jpg) |

## Connecting real devices

The bridge is a small program for a computer in your home. It connects outwards to the server, so you open no port. Get a pairing code under **Bridges**, then:

```bash
go build -o bridge ./cmd/bridge
./bridge -server https://home.example.com -pair ABCD-EFGH -mqtt 127.0.0.1:1883
```

The code works once. The bridge keeps its own key in `bridge.key` and later starts without `-pair`. Devices that announce themselves over MQTT appear on the page **Bridges**, where you add the ones you want. User and password of the broker come from `BRIDGE_MQTT_USER` and `BRIDGE_MQTT_PASSWORD`, and `tls://broker:8883` encrypts the connection.

Devices without announcements go into a file that you name with `-config`:

```json
{"devices": [
  {"key": "rail", "name": "Towel rail", "kind": "plug",
   "get": "http://192.168.1.40/status", "poll": 15,
   "values": {"on": {"path": "relay.on"}, "power": {"path": "meter.0.watts"}},
   "set": {"on": {"url": "http://192.168.1.40/relay", "method": "POST", "body": "{\"on\": {{value}}}", "on": "true", "off": "false"}}},
  {"key": "attic", "name": "Attic", "kind": "climate",
   "values": {"temperature": {"topic": "attic/climate", "path": "t"}}}
]}
```

A command lives for 30 seconds, or 15 for sensitive devices. If the bridge is away it expires and is never carried out late. A device counts as switched only after it has reported so.

## API example

```bash
curl -X POST http://127.0.0.1:8080/api/v1/flows \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"name": "Hall light off at midnight",
       "flow": {"when": [{"do": "time", "at": "00:00"}],
                "then": [{"do": "set", "dev": 4, "prop": "on", "val": {"n": 0}}]}}'
```

The answer contains the flow in plain words. It is switched off. Try it on yesterday:

```bash
curl "http://127.0.0.1:8080/api/v1/flows/1/try?with=all" \
  -H "Authorization: Bearer $API_KEY"
```

More examples are on the page `/docs` of your installation.

## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export in every module |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Devices, bridges, guests, tariff, permission for sensitive devices, team, API keys, model connection, activity log |
| Editor | Build, try and switch flows, rooms, locks and heaters by hand |
| Viewer | Household member: look at everything, use lamps, blinds and modes, own presence. No locks, alarms, garage doors or heaters |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/homey-alternative-source-code.git
cd homey-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database and the encryption key.

## Connecting a language model

Optional. Everything works without a model. With any OpenAI-compatible endpoint, one sentence becomes a **draft** of a flow. The draft passes the same checks as a flow from the board, is stored switched off, cannot permit itself to move a lock, and cannot start before a person has confirmed that they read it.

What the model receives: your sentence and the names, rooms and kinds of your devices. It receives no history, no people and no presence. The connection was tested with a small stand-in server, not with a real model, so judge the quality of drafts with your own.

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/flow        cards, machine, trials, finder, plain reading, sun and tariff (no database)
internal/app         pages, API and storage of the home
internal/bridge      MQTT and HTTP for the bridge
cmd/bridge           the bridge program
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- The bridge was tested with a small MQTT broker and HTTP devices written for the tests. No product of a named maker and no other broker was tested.
- Discovery messages are read in the Home Assistant style for lights, switches, fans, locks, covers, sensors and binary sensors. Templates are limited to `{{ value }}` and `{{ value_json.x }}`; a device with anything else is left out and named in the log of the bridge.
- Colours of lamps, cameras, music and voice are not supported. Zigbee, Z-Wave and Matter need a separate gateway that speaks MQTT.
- A trial knows what sensors recorded, not what they would have recorded. A room does not get warmer in a trial.
- This is not an alarm system. Do not rely on it for smoke, water, burglary or medical alarms.
- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

## Notice

Switchplate is an independent project. It is not affiliated with, endorsed by or connected to Homey, Athom or Home Assistant. Those names belong to their owners and are used only to describe what this project is an alternative to and which message style it reads. All people, homes and values in the demo are invented.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
