# Fire/EMS Alerts → GroupMe Webhook (Docker Setup)

## 1. Repo Layout

Expected files in the project directory:

    app.py           # Flask app / webhook logic
    requirements.txt # Python dependencies
    Dockerfile       # Container build definition
    .dockerignore
    .env             # Local environment variables (NOT committed)

## 2. Environment Variables

Create a `.env` file in the repo root with:

    MAPBOX_ACCESS_TOKEN=pk.xxxxxxx
    GROUPME_ACCESS_TOKEN=xxxxxxxxxxxxxxxxxxxx
    GROUPME_BOT_ID=xxxxxxxxxxxxxxxxxxxx

Notes:
- MAPBOX_ACCESS_TOKEN: required for static map images. If missing, only text is sent.
- GROUPME_ACCESS_TOKEN: required for image uploads to image.groupme.com. If missing, image upload fails but bot text post can still work.
- GROUPME_BOT_ID: required; without it, the app cannot send messages to GroupMe.

## 3. Build Docker Image

From the repo root:

    docker build -t fire-ems-alerts-webhook .

This uses your Dockerfile, installing requirements and exposing the app (typically via gunicorn using `app:app`).

## 4. Run Docker Container

Run the container and load env vars from `.env`:

    docker run --rm \
      --env-file .env \
      -p 8000:8000 \
      fire-ems-alerts-webhook

The service will now listen on:

    http://localhost:8000/

Adjust the mapped port if needed.

## 5. Webhook Endpoint

- Method: POST
- Path: /
- Content-Type: application/json

The app expects a CAD-style alert payload. Simplified example:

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

The script:
- Validates source/agency against VALID_SOURCES and VALID_AGENCY_NAMES.
- Converts the received timestamp from UTC to US/Eastern (or uses current time).
- Optionally generates a Mapbox static map and uploads it to GroupMe.
- Posts a formatted message (and optional image) to the GroupMe bot.

## 6. Local Test via curl

With the container running:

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

On success, you should get a 200 response and see a message in the configured GroupMe group.
