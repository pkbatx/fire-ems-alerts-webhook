import logging
from flask import Flask, request, jsonify
import requests
from datetime import datetime
import pytz
import os

app = Flask(__name__)

# -----------------------------------------------------------------------------
# Logging
# -----------------------------------------------------------------------------
logging.basicConfig(level=logging.INFO)
logger = logging.getLogger(__name__)

# -----------------------------------------------------------------------------
# Env vars
# -----------------------------------------------------------------------------
MAPBOX_ACCESS_TOKEN = os.getenv('MAPBOX_ACCESS_TOKEN')
GROUPME_ACCESS_TOKEN = os.getenv('GROUPME_ACCESS_TOKEN')
GROUPME_BOT_ID = os.getenv('GROUPME_BOT_ID')

# -----------------------------------------------------------------------------
# Config / constants
# -----------------------------------------------------------------------------
VALID_SOURCES = {
    "1427", "1428", "2101", "2104", "48FO", "ABFD", "ATFD", "BTFD", "BTFO", "BVFD",
    "EMVA", "EPIK", "FEFD", "FEFO", "FPIK", "FRFD", "FTFO", "GTFD", "HBFD", "HBPD",
    "HLFD", "HMFD", "HPFD", "HPFO", "HTFD", "LTFD", "LTFO", "MCFD", "MCTY", "MTFD",
    "MTFO", "NJFF", "NPS", "NWFD", "OBFD", "ORAG", "OTH", "PCFD", "PIKE", "PVFD",
    "SBFD", "SCEM", "SCFM", "SCSO", "SCTY", "SDFD", "STFD", "SWFD", "SXFD",
    "SXFO", "SYFD", "SYFO", "VTFD", "WCTY", "WTFD", "WTFO"
}

VALID_AGENCY_NAMES = {
    "Sparta Twp FD",
    "NFD - Netcong",
    # Extend as needed
}

# -----------------------------------------------------------------------------
# Webhook
# -----------------------------------------------------------------------------
@app.route('/', methods=['POST'])
def webhook():
    logger.info("Received a POST request.")

    data = request.get_json(silent=True)
    if not isinstance(data, dict):
        logger.error("Invalid or missing JSON body.")
        return jsonify({'error': 'Invalid or missing JSON body'}), 400

    logger.info(f"Received JSON data: {data}")

    try:
        utc_time, address, cross_street, latitude, longitude, details, source, agency_name = parse_alert_data(data)
        logger.info(
            "Parsed alert data: utc_time=%s, address=%s, cross_street=%s, "
            "latitude=%s, longitude=%s, details=%s, source=%s, agency_name=%s",
            utc_time, address, cross_street, latitude, longitude, details, source, agency_name
        )
    except Exception as e:
        logger.exception("Failed to parse alert data.")
        # Treat as "ignored" but explicit in response so you see why.
        return jsonify({'status': 'ignored', 'reason': f'parse_error: {e}'}), 200

    # Validate source/agency
    if not is_valid_source(source, agency_name):
        logger.info("Ignoring alert with source='%s' and agency_name='%s'", source, agency_name)
        return jsonify({'status': 'ignored', 'reason': 'invalid_source_or_agency'}), 200

    # Convert time (fallback to now if bad timestamp)
    eastern_time = convert_to_eastern_time(utc_time)
    logger.info("Converted time to Eastern: %s", eastern_time)

    # Build map URL (may return None if we can’t)
    map_url = generate_map_url(latitude, longitude)
    logger.info("Generated map URL: %s", map_url)

    # Try to upload map image – but do not fail the whole request if this breaks
    groupme_image_url = None
    if map_url:
        try:
            groupme_image_url = upload_image_to_groupme(map_url)
            logger.info("Uploaded image to GroupMe: %s", groupme_image_url)
        except Exception:
            logger.exception("Failed to upload map image to GroupMe; proceeding without image.")
            groupme_image_url = None

    # Prepare message
    message_text = (
        f"Alert Received at {eastern_time}\n"
        f"Address: {address}\n"
        f"Cross Street: {cross_street}\n"
        f"Description: {details}"
    )

    # Sending to GroupMe is the core behavior – if this fails, return 500
    try:
        send_groupme_message(message_text, groupme_image_url)
        logger.info("Sent message to GroupMe.")
    except Exception as e:
        logger.exception("Failed to send message to GroupMe.")
        return jsonify({'error': f'groupme_send_failed: {e}'}), 500

    return jsonify({'status': 'ok'}), 200

# -----------------------------------------------------------------------------
# Parsing / validation helpers
# -----------------------------------------------------------------------------
def parse_alert_data(data):
    """
    Be tolerant of slightly different payload shapes.
    Expected primary shape:
        {
          "alert": {
            "normalized_message": {
              ...
            }
          },
          "agency": { "name": "..." }
        }
    If "alert" or "normalized_message" are missing, fall back to top-level.
    """

    # Prefer nested alert object, but fall back gracefully
    alert = data.get('alert') or data
    normalized_message = (
        alert.get('normalized_message')
        or alert.get('message')
        or {}
    )

    if not normalized_message:
        raise ValueError("Missing 'normalized_message' or equivalent in payload")

    # Time
    utc_time = normalized_message.get('received')

    # Address construction – tolerate missing pieces
    address = normalized_message.get('address', '') or ''
    city = normalized_message.get('city', '') or ''
    state = normalized_message.get('state', '') or ''
    parts = [p for p in [address, city, state] if p]
    full_address = ", ".join(parts) if parts else "Unknown address"

    cross_street = normalized_message.get('cross_street', '') or ''

    # Lat/lon may be numeric or string – keep as string but note empties
    lat = normalized_message.get('lat')
    lon = normalized_message.get('lon')
    latitude = str(lat) if lat not in (None, '') else ''
    longitude = str(lon) if lon not in (None, '') else ''

    details = normalized_message.get('details', '') or ''
    source = (normalized_message.get('source') or '').strip()

    agency_name = (data.get('agency', {}) or {}).get('name', '') or ''

    if not utc_time:
        # Do not hard-fail; just log and let time function fall back to "now"
        logger.warning("Missing 'received' timestamp in data; will use current time.")
        utc_time = None

    # Lat/lon are optional but we log if missing so you see it
    if not latitude or not longitude:
        logger.warning("Missing latitude/longitude; will skip map image generation.")
        latitude = ''
        longitude = ''

    return utc_time, full_address, cross_street, latitude, longitude, details, source, agency_name

def is_valid_source(source, agency_name):
    """
    - If 'source' has any valid code (split on CR/LF), treat as valid.
    - If no valid source, fall back to agency_name check.
    """
    if source:
        source_codes = source.replace('\r', '\n').split('\n')
        for raw_code in source_codes:
            code = raw_code.strip()
            if not code:
                continue
            logger.debug("Checking source code: '%s'", code)
            if code in VALID_SOURCES:
                logger.info("Source code '%s' is valid.", code)
                return True

    # If no valid source matched, fall back to agency name
    logger.info("Source missing or not in list; checking agency name '%s'.", agency_name)
    if agency_name in VALID_AGENCY_NAMES:
        logger.info("Agency name '%s' is valid.", agency_name)
        return True

    logger.info("Agency name '%s' not recognized as valid.", agency_name)
    return False

# -----------------------------------------------------------------------------
# Time / map helpers
# -----------------------------------------------------------------------------
def convert_to_eastern_time(utc_time_epoch):
    utc_zone = pytz.timezone('UTC')
    eastern_zone = pytz.timezone('US/Eastern')

    if utc_time_epoch is None:
        logger.warning("utc_time_epoch is None; using current time.")
        eastern_now = datetime.now(eastern_zone)
        return eastern_now.strftime('%Y-%m-%d %I:%M:%S %p')

    try:
        ts = float(utc_time_epoch)
    except (TypeError, ValueError):
        logger.warning("Invalid utc_time_epoch=%r; using current time.", utc_time_epoch)
        eastern_now = datetime.now(eastern_zone)
        return eastern_now.strftime('%Y-%m-%d %I:%M:%S %p')

    utc_dt = utc_zone.localize(datetime.utcfromtimestamp(ts))
    eastern_dt = utc_dt.astimezone(eastern_zone)
    return eastern_dt.strftime('%Y-%m-%d %I:%M:%S %p')

def generate_map_url(latitude, longitude):
    if not MAPBOX_ACCESS_TOKEN:
        logger.warning("MAPBOX_ACCESS_TOKEN not set; skipping map URL generation.")
        return None
    if not latitude or not longitude:
        logger.warning("Latitude/longitude missing; skipping map URL generation.")
        return None

    map_url = (
        "https://api.mapbox.com/styles/v1/mapbox/streets-v11/static/"
        f"pin-s+555555({longitude},{latitude})/"
        f"{longitude},{latitude},14,0/600x600@2x"
        f"?access_token={MAPBOX_ACCESS_TOKEN}"
    )
    return map_url

# -----------------------------------------------------------------------------
# GroupMe helpers
# -----------------------------------------------------------------------------
def upload_image_to_groupme(image_url):
    if not GROUPME_ACCESS_TOKEN:
        raise RuntimeError("GROUPME_ACCESS_TOKEN not set; cannot upload images.")

    logger.info("Downloading map image from %s", image_url)
    image_resp = requests.get(image_url, timeout=10)
    image_resp.raise_for_status()
    image_data = image_resp.content

    headers = {
        'X-Access-Token': GROUPME_ACCESS_TOKEN,
        'Content-Type': 'image/jpeg',
    }

    upload_resp = requests.post(
        'https://image.groupme.com/pictures',
        headers=headers,
        data=image_data,
        timeout=10,
    )
    upload_resp.raise_for_status()
    image_json = upload_resp.json()
    return image_json['payload']['picture_url']

def send_groupme_message(text, image_url=None):
    if not GROUPME_BOT_ID:
        raise RuntimeError("GROUPME_BOT_ID not set; cannot send messages.")
    if not GROUPME_ACCESS_TOKEN:
        # Not strictly required for bot post, but if you're using it elsewhere, check here too.
        logger.warning("GROUPME_ACCESS_TOKEN not set; bot post may still work but token is missing.")

    message_data = {
        'bot_id': GROUPME_BOT_ID,
        'text': text,
    }

    if image_url:
        message_data['attachments'] = [{
            'type': 'image',
            'url': image_url,
        }]

    logger.info("Posting message to GroupMe: %s", message_data)
    resp = requests.post(
        'https://api.groupme.com/v3/bots/post',
        json=message_data,
        timeout=10,
    )
    resp.raise_for_status()