package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPort               = "8000"
	maxRequestBodyBytes       = 1 << 20
	csvSourceCodeHeader       = "source_code"
	csvAgencyNameHeader       = "agency_name"
	mapboxStylePath           = "https://api.mapbox.com/styles/v1/mapbox/streets-v11/static/"
	mapboxMarkerColor         = "555555"
	mapboxZoom                = 14
	mapboxSize                = "600x600@2x"
	groupMeBotMessageEndpoint = "https://api.groupme.com/v3/bots/post"
	groupMeImageEndpoint      = "https://image.groupme.com/pictures"
)

var (
	defaultValidSources = []string{
		"1427", "1428", "2101", "2104", "48FO", "ABFD", "ATFD", "BTFD", "BTFO", "BVFD",
		"EMVA", "EPIK", "FEFD", "FEFO", "FPIK", "FRFD", "FTFO", "GTFD", "HBFD", "HBPD",
		"HLFD", "HMFD", "HPFD", "HPFO", "HTFD", "LTFD", "LTFO", "MCFD", "MCTY", "MTFD",
		"MTFO", "NJFF", "NPS", "NWFD", "OBFD", "ORAG", "OTH", "PCFD", "PIKE", "PVFD",
		"SBFD", "SCEM", "SCFM", "SCSO", "SCTY", "SDFD", "STFD", "SWFD", "SXFD",
		"SXFO", "SYFD", "SYFO", "VTFD", "WCTY", "WTFD", "WTFO",
	}
	defaultValidAgencies = []string{
		"Sparta Twp FD",
		"NFD - Netcong",
	}
)

type server struct {
	logger        *log.Logger
	mapboxToken   string
	groupMeToken  string
	groupMeBotID  string
	validSources  map[string]struct{}
	validAgencies map[string]struct{}
	httpClient    *http.Client
	easternZone   *time.Location
}

type alertData struct {
	utcTime     *string
	address     string
	crossStreet string
	latitude    string
	longitude   string
	details     string
	source      string
	agencyName  string
}

type webhookResponse struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
}

func main() {
	logger := log.New(os.Stdout, "", log.LstdFlags|log.LUTC)

	mapboxToken := strings.TrimSpace(os.Getenv("MAPBOX_ACCESS_TOKEN"))
	groupMeToken := strings.TrimSpace(os.Getenv("GROUPME_ACCESS_TOKEN"))
	groupMeBotID := strings.TrimSpace(os.Getenv("GROUPME_BOT_ID"))
	csvPath := strings.TrimSpace(os.Getenv("VALID_SOURCES_CSV"))

	eastern, err := time.LoadLocation("America/New_York")
	if err != nil {
		logger.Fatalf("failed to load time zone: %v", err)
	}

	validSources, validAgencies, err := loadValidationConfig(csvPath, logger)
	if err != nil {
		logger.Fatalf("failed to load validation config: %v", err)
	}

	srv := &server{
		logger:        logger,
		mapboxToken:   mapboxToken,
		groupMeToken:  groupMeToken,
		groupMeBotID:  groupMeBotID,
		validSources:  validSources,
		validAgencies: validAgencies,
		httpClient:    &http.Client{Timeout: 15 * time.Second},
		easternZone:   eastern,
	}

	http.HandleFunc("/", srv.handleWebhook)

	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = defaultPort
	}

	logger.Printf("starting server on :%s", port)
	if err := http.ListenAndServe(":"+port, nil); err != nil {
		logger.Fatalf("server failed: %v", err)
	}
}

func loadValidationConfig(csvPath string, logger *log.Logger) (map[string]struct{}, map[string]struct{}, error) {
	if csvPath == "" {
		sources := make(map[string]struct{}, len(defaultValidSources))
		for _, source := range defaultValidSources {
			sources[source] = struct{}{}
		}

		agencies := make(map[string]struct{}, len(defaultValidAgencies))
		for _, agency := range defaultValidAgencies {
			agencies[agency] = struct{}{}
		}

		logger.Println("no CSV path provided; using built-in validation lists")
		return sources, agencies, nil
	}

	sources := make(map[string]struct{})
	agencies := make(map[string]struct{})

	file, err := os.Open(filepath.Clean(csvPath))
	if err != nil {
		return nil, nil, fmt.Errorf("open CSV file: %w", err)
	}
	defer file.Close()

	reader := csv.NewReader(file)
	reader.TrimLeadingSpace = true

	headers, err := reader.Read()
	if err != nil {
		return nil, nil, fmt.Errorf("read CSV headers: %w", err)
	}

	headerIndex := map[string]int{}
	for i, header := range headers {
		headerIndex[strings.ToLower(strings.TrimSpace(header))] = i
	}

	sourceIdx, ok := headerIndex[csvSourceCodeHeader]
	if !ok {
		return nil, nil, fmt.Errorf("CSV missing required '%s' header", csvSourceCodeHeader)
	}

	agencyIdx, hasAgency := headerIndex[csvAgencyNameHeader]

	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read CSV row: %w", err)
		}

		if sourceIdx >= len(row) {
			return nil, nil, fmt.Errorf("row missing source code column: %v", row)
		}

		code := strings.TrimSpace(row[sourceIdx])
		if code != "" {
			sources[code] = struct{}{}
		}

		if hasAgency && agencyIdx < len(row) {
			agency := strings.TrimSpace(row[agencyIdx])
			if agency != "" {
				agencies[agency] = struct{}{}
			}
		}
	}

	if len(sources) == 0 && len(agencies) == 0 {
		return nil, nil, fmt.Errorf("CSV %s contained no usable entries", csvPath)
	}

	logger.Printf("loaded %d valid sources and %d valid agencies from CSV %s", len(sources), len(agencies), csvPath)
	return sources, agencies, nil
}

func (s *server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)

	var payload map[string]any
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&payload); err != nil {
		s.writeJSON(w, http.StatusBadRequest, webhookResponse{Status: "error", Error: "invalid JSON body"})
		s.logger.Printf("invalid JSON body: %v", err)
		return
	}

	alert, err := s.parseAlertData(payload)
	if err != nil {
		s.logger.Printf("failed to parse alert data: %v", err)
		s.writeJSON(w, http.StatusOK, webhookResponse{Status: "ignored", Reason: "parse_error"})
		return
	}

	if !s.isValidSource(alert.source, alert.agencyName) {
		s.logger.Printf("ignoring alert with source '%s' and agency '%s'", alert.source, alert.agencyName)
		s.writeJSON(w, http.StatusOK, webhookResponse{Status: "ignored", Reason: "invalid_source_or_agency"})
		return
	}

	timestamp := s.convertToEasternTime(alert.utcTime)
	mapURL := s.generateMapURL(alert.latitude, alert.longitude)

	var groupMeImageURL string
	if mapURL != "" {
		uploaded, err := s.uploadImageToGroupMe(r.Context(), mapURL)
		if err != nil {
			s.logger.Printf("failed to upload map image: %v", err)
		} else {
			groupMeImageURL = uploaded
		}
	}

	message := fmt.Sprintf(
		"Alert Received at %s\nAddress: %s\nCross Street: %s\nDescription: %s",
		timestamp,
		alert.address,
		alert.crossStreet,
		alert.details,
	)

	if err := s.sendGroupMeMessage(r.Context(), message, groupMeImageURL); err != nil {
		s.logger.Printf("failed to send GroupMe message: %v", err)
		s.writeJSON(w, http.StatusInternalServerError, webhookResponse{Status: "error", Error: "groupme_send_failed"})
		return
	}

	s.writeJSON(w, http.StatusOK, webhookResponse{Status: "ok"})
}

func (s *server) parseAlertData(data map[string]any) (alertData, error) {
	alertSection := asMap(data["alert"])
	if len(alertSection) == 0 {
		alertSection = data
	}

	normalized := asMap(alertSection["normalized_message"])
	if len(normalized) == 0 {
		normalized = asMap(alertSection["message"])
	}

	if len(normalized) == 0 {
		return alertData{}, errors.New("missing normalized_message or equivalent")
	}

	utcTime := optionalString(normalized["received"])
	addressParts := []string{optionalString(normalized["address"]), optionalString(normalized["city"]), optionalString(normalized["state"])}
	var fullAddressParts []string
	for _, part := range addressParts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			fullAddressParts = append(fullAddressParts, trimmed)
		}
	}

	fullAddress := "Unknown address"
	if len(fullAddressParts) > 0 {
		fullAddress = strings.Join(fullAddressParts, ", ")
	}

	crossStreet := strings.TrimSpace(optionalString(normalized["cross_street"]))

	latitude := strings.TrimSpace(optionalString(normalized["lat"]))
	longitude := strings.TrimSpace(optionalString(normalized["lon"]))
	if latitude == "" || longitude == "" {
		s.logger.Println("missing latitude or longitude; map image will be skipped")
		latitude = ""
		longitude = ""
	}

	details := strings.TrimSpace(optionalString(normalized["details"]))
	source := strings.TrimSpace(optionalString(normalized["source"]))
	agencyName := strings.TrimSpace(optionalString(asMap(data["agency"])["name"]))

	return alertData{
		utcTime:     stringPointerOrNil(utcTime),
		address:     fullAddress,
		crossStreet: crossStreet,
		latitude:    latitude,
		longitude:   longitude,
		details:     details,
		source:      source,
		agencyName:  agencyName,
	}, nil
}

func (s *server) isValidSource(source, agencyName string) bool {
	if source != "" {
		for _, part := range strings.Split(strings.ReplaceAll(source, "\r", "\n"), "\n") {
			code := strings.TrimSpace(part)
			if code == "" {
				continue
			}
			if _, ok := s.validSources[code]; ok {
				return true
			}
		}
	}

	if agencyName != "" {
		if _, ok := s.validAgencies[agencyName]; ok {
			return true
		}
	}

	return false
}

func (s *server) convertToEasternTime(epoch *string) string {
	now := time.Now().In(s.easternZone)
	if epoch == nil || *epoch == "" {
		return now.Format("2006-01-02 03:04:05 PM")
	}

	ts, err := strconv.ParseFloat(*epoch, 64)
	if err != nil {
		s.logger.Printf("invalid received timestamp '%s'; using current time", *epoch)
		return now.Format("2006-01-02 03:04:05 PM")
	}

	utcTime := time.Unix(int64(ts), 0).UTC()
	eastern := utcTime.In(s.easternZone)
	return eastern.Format("2006-01-02 03:04:05 PM")
}

func (s *server) generateMapURL(latitude, longitude string) string {
	if s.mapboxToken == "" {
		return ""
	}
	if latitude == "" || longitude == "" {
		return ""
	}

	marker := fmt.Sprintf("pin-s+%s(%s,%s)", mapboxMarkerColor, longitude, latitude)
	return fmt.Sprintf("%s%s/%s,%s,%d,0/%s?access_token=%s", mapboxStylePath, marker, longitude, latitude, mapboxZoom, mapboxSize, s.mapboxToken)
}

func (s *server) uploadImageToGroupMe(ctx context.Context, imageURL string) (string, error) {
	if s.groupMeToken == "" {
		return "", errors.New("GROUPME_ACCESS_TOKEN not set; cannot upload images")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return "", fmt.Errorf("create image request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download map image: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("map image download failed: status %s", resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read map image: %w", err)
	}

	uploadReq, err := http.NewRequestWithContext(ctx, http.MethodPost, groupMeImageEndpoint, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create image upload request: %w", err)
	}

	uploadReq.Header.Set("X-Access-Token", s.groupMeToken)
	uploadReq.Header.Set("Content-Type", "image/jpeg")

	uploadResp, err := s.httpClient.Do(uploadReq)
	if err != nil {
		return "", fmt.Errorf("upload image: %w", err)
	}
	defer uploadResp.Body.Close()

	if uploadResp.StatusCode < 200 || uploadResp.StatusCode >= 300 {
		return "", fmt.Errorf("upload image failed: status %s", uploadResp.Status)
	}

	var uploadPayload struct {
		Payload struct {
			PictureURL string `json:"picture_url"`
		} `json:"payload"`
	}

	if err := json.NewDecoder(uploadResp.Body).Decode(&uploadPayload); err != nil {
		return "", fmt.Errorf("decode upload response: %w", err)
	}

	if uploadPayload.Payload.PictureURL == "" {
		return "", errors.New("upload response missing picture_url")
	}

	return uploadPayload.Payload.PictureURL, nil
}

func (s *server) sendGroupMeMessage(ctx context.Context, text, imageURL string) error {
	if s.groupMeBotID == "" {
		return errors.New("GROUPME_BOT_ID not set; cannot send messages")
	}
	if s.groupMeToken == "" {
		s.logger.Println("warning: GROUPME_ACCESS_TOKEN not set; attempting bot post without token")
	}

	payload := map[string]any{
		"bot_id": s.groupMeBotID,
		"text":   text,
	}

	if imageURL != "" {
		payload["attachments"] = []map[string]string{{"type": "image", "url": imageURL}}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, groupMeBotMessageEndpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	if s.groupMeToken != "" {
		req.Header.Set("X-Access-Token", s.groupMeToken)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GroupMe message failed: status %s", resp.Status)
	}

	return nil
}

func (s *server) writeJSON(w http.ResponseWriter, status int, payload webhookResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		s.logger.Printf("failed to write response: %v", err)
	}
}

func asMap(value any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	if m, ok := value.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func optionalString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	case int, int8, int16, int32, int64:
		return fmt.Sprintf("%d", v)
	case uint, uint8, uint16, uint32, uint64:
		return fmt.Sprintf("%d", v)
	default:
		return ""
	}
}

func stringPointerOrNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
