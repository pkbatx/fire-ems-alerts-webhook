# Fire/EMS Alerts → GroupMe Webhook (Go)

Production-ready webhook service written in Go. It receives CAD-style alert payloads, validates them against approved sources or agency names, and forwards formatted messages (plus optional map images) to a configured GroupMe bot.

## 1. Environment Variables
Create a `.env` file or otherwise export the following:

- `GROUPME_BOT_ID` (required): GroupMe bot ID used to post messages.
- `GROUPME_ACCESS_TOKEN` (required for image uploads, optional for text-only): API token used to upload map images and as an access token on message posts.
- `MAPBOX_ACCESS_TOKEN` (optional): Enables static map generation when latitude/longitude are present.
- `VALID_SOURCES_CSV` (optional): Absolute or relative path to a CSV file defining allowed sources and agency names. When unset, the built-in validation lists are used.
- `PORT` (optional): HTTP port to bind. Defaults to `8000`.

## 2. CSV Validation Schema
If you want to manage valid sources via configuration, provide a CSV file with headers:

```
source_code,agency_name
```

- `source_code` (required): Source identifier that should be treated as valid.
- `agency_name` (optional): Agency name that should also be accepted as valid. Leave blank if unused.

Set `VALID_SOURCES_CSV` to point at the CSV file. When a CSV path is provided, only entries from that file are used for validation (built-in defaults are skipped). A sample file is included at `valid_sources.csv`:

```
source_code,agency_name
SXFD,Sparta Twp FD
SXFO,
NFD - Netcong,NFD - Netcong
2101,
ABFD,Any Borough FD
```

## 3. Build and Run Locally

```bash
go build -o fire-ems-alerts-webhook ./...
./fire-ems-alerts-webhook
```

Or run without building:

```bash
go run ./...
```

The service starts on `http://localhost:8000/` unless a different `PORT` is provided.

## 4. Docker

Build and run the production image:

```bash
docker build -t fire-ems-alerts-webhook .

docker run --rm \
  --env-file .env \
  -p 8000:8000 \
  fire-ems-alerts-webhook
```

## 5. Webhook Endpoint

- Method: `POST`
- Path: `/`
- Content-Type: `application/json`

Expected payload (fields are tolerated when missing):

```json
{
  "alert": {
    "normalized_message": {
      "received": "1732228960",
      "address": "123 Main St",
      "city": "Sparta",
      "state": "NJ",
      "cross_street": "Maple Ave",
      "lat": "41.0123",
      "lon": "-74.1234",
      "details": "TEST ALERT",
      "source": "SXFD"
    }
  },
  "agency": {
    "name": "Sparta Twp FD"
  }
}
```

Behavior:
- Parses payloads tolerant of missing fields and falls back to top-level data when needed.
- Validates sources (split on CR/LF) or agency names against the configured lists/CSV.
- Converts the received timestamp to US/Eastern, defaulting to current time when absent or invalid.
- Generates a Mapbox static map URL when coordinates and `MAPBOX_ACCESS_TOKEN` are present, uploads to GroupMe when `GROUPME_ACCESS_TOKEN` is set, and attaches the resulting image to the GroupMe message.
- Posts a formatted message (with optional image) to GroupMe; failures to send respond with HTTP 500 while parse/validation failures return `status: ignored` with HTTP 200.

## 6. Local Test via curl

With the service running:

```bash
curl -X POST http://localhost:8000/ \
  -H "Content-Type: application/json" \
  -d '{
    "alert": {
      "normalized_message": {
        "received": "1732228960",
        "address": "123 Main St",
        "city": "Sparta",
        "state": "NJ",
        "cross_street": "Maple Ave",
        "lat": "41.0123",
        "lon": "-74.1234",
        "details": "TEST ALERT",
        "source": "SXFD"
      }
    },
    "agency": {
      "name": "Sparta Twp FD"
    }
  }'
```

You should receive a `200` response. If configured, the GroupMe bot posts the alert with a map image.
