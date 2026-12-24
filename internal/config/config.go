package config

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Debug                   bool
	SendTextEvent           bool
	RestAPIEnable           bool
	ShortEventMessageFormat bool
	IncludeThumbnailEvent   bool
	IncludeClipEvent        bool
	IncludePreviewEvent     bool
	SendPhotoFirst          bool
	FrigateEventLimit       int
	SleepTime               int
	TimeWaitSave            int
	RedisDB                 int
	RedisProtocol           int
	RedisTTL                int
	WatchDogSleepTime       int
	EventBeforeSeconds      int
	StartupLookback         int
	FFmpegThreads           int
	EventWorkers            int
	MediaDownloadTimeout    int
	ClipRetryTimeout        int
	TelegramChatID          int64
	TelegramBotToken        string
	FrigateURL              string
	FrigateExternalURL      string
	RedisAddr               string
	RedisPassword           string
	RestAPIListenAddr       string
	RestAPIKey              string
	SwaggerHost             string
	FrigateIncludeCamera    []string
	FrigateExcludeCamera    []string
	FrigateExcludeLabel     []string
	FrigateIncludeLabel     []string
	FrigateExcludeZone      []string
	FrigateIncludeZone      []string
	TelegramEnable          bool
	WhatsAppEnable          bool
	WhatsAppIncludeClip     bool
	WhatsAppCooldown        int
	WhatsAppMaxPerHour      int
	WhatsAppMaxAge          int
	WhatsAppMaxClipMB       int
	WhatsAppAPIURL          string
	WhatsAppAPIUser         string
	WhatsAppAPIPassword     string
	WhatsAppDeviceID        string
	WhatsAppRecipients      []string
	WhatsAppIncludeCamera   []string
	WhatsAppExcludeCamera   []string
	WhatsAppIncludeLabel    []string
	WhatsAppExcludeLabel    []string
	WhatsAppIncludeZone     []string
	WhatsAppExcludeZone     []string
}

// New returns a new Config struct
func New() *Config {
	return &Config{
		TelegramBotToken:        getEnv("TELEGRAM_BOT_TOKEN", ""),
		FrigateURL:              getEnv("FRIGATE_URL", "http://localhost:5000"),
		FrigateEventLimit:       getEnvAsInt("FRIGATE_EVENT_LIMIT", 100),
		Debug:                   getEnvAsBool("DEBUG", false),
		TelegramChatID:          getEnvAsInt64("TELEGRAM_CHAT_ID", 0),
		SleepTime:               getEnvAsInt("SLEEP_TIME", 5),
		TimeWaitSave:            getEnvAsInt("TIME_WAIT_SAVE", 30),
		WatchDogSleepTime:       getEnvAsInt("WATCH_DOG_SLEEP_TIME", 3),
		FrigateExternalURL:      getEnv("FRIGATE_EXTERNAL_URL", "http://localhost:5000"),
		RedisAddr:               getEnv("REDIS_ADDR", "localhost:6379"),
		RedisPassword:           getEnv("REDIS_PASSWORD", ""),
		RedisDB:                 getEnvAsInt("REDIS_DB", 0),
		RedisProtocol:           getEnvAsInt("REDIS_PROTOCOL", 3),
		RedisTTL:                getEnvAsInt("REDIS_TTL", 1209600), // 14 days
		EventBeforeSeconds:      getEnvAsInt("EVENT_BEFORE_SECONDS", 0),
		StartupLookback:         getEnvAsInt("STARTUP_LOOKBACK_SECONDS", 3600),
		EventWorkers:            getEnvAsInt("EVENT_WORKERS", 1),
		MediaDownloadTimeout:    getEnvAsInt("MEDIA_DOWNLOAD_TIMEOUT", 300),
		ClipRetryTimeout:        getEnvAsInt("CLIP_RETRY_TIMEOUT", 300),
		SendTextEvent:           getEnvAsBool("SEND_TEXT_EVENT", false),
		FrigateExcludeCamera:    getEnvAsSlice("FRIGATE_EXCLUDE_CAMERA", []string{"None"}, ","),
		FrigateIncludeCamera:    getEnvAsSlice("FRIGATE_INCLUDE_CAMERA", []string{"All"}, ","),
		FrigateExcludeLabel:     getEnvAsSlice("FRIGATE_EXCLUDE_LABEL", []string{"None"}, ","),
		FrigateIncludeLabel:     getEnvAsSlice("FRIGATE_INCLUDE_LABEL", []string{"All"}, ","),
		FrigateExcludeZone:      getEnvAsSlice("FRIGATE_EXCLUDE_ZONE", []string{"None"}, ","),
		FrigateIncludeZone:      getEnvAsSlice("FRIGATE_INCLUDE_ZONE", []string{"All"}, ","),
		RestAPIEnable:           getEnvAsBool("REST_API_ENABLE", false),
		ShortEventMessageFormat: getEnvAsBool("SHORT_EVENT_MESSAGE_FORMAT", false),
		IncludeThumbnailEvent:   getEnvAsBool("INCLUDE_THUMBNAIL_EVENT", true),
		IncludeClipEvent:        getEnvAsBool("INCLUDE_CLIP_EVENT", true),
		IncludePreviewEvent:     getEnvAsBool("INCLUDE_PREVIEW_EVENT", true),
		SendPhotoFirst:          getEnvAsBool("SEND_PHOTO_FIRST", true),
		FFmpegThreads:           getEnvAsInt("FFMPEG_THREADS", 1),
		RestAPIListenAddr:       getEnv("REST_API_LISTEN_ADDR", ":8080"),
		RestAPIKey:              getEnv("REST_API_KEY", ""),
		SwaggerHost:             getEnv("SWAGGER_HOST", "localhost:8080"),
		TelegramEnable:          getEnvAsBool("TELEGRAM_ENABLE", true),
		WhatsAppEnable:          getEnvAsBool("WHATSAPP_ENABLE", false),
		WhatsAppIncludeClip:     getEnvAsBool("WHATSAPP_INCLUDE_CLIP", true),
		WhatsAppCooldown:        getEnvAsInt("WHATSAPP_COOLDOWN", 300),
		WhatsAppMaxPerHour:      getEnvAsInt("WHATSAPP_MAX_PER_HOUR", 20),
		WhatsAppMaxAge:          getEnvAsInt("WHATSAPP_MAX_AGE", 900),
		WhatsAppMaxClipMB:       getEnvAsInt("WHATSAPP_MAX_CLIP_MB", 16),
		WhatsAppAPIURL:          getEnv("WHATSAPP_API_URL", "http://localhost:3100"),
		WhatsAppAPIUser:         getEnv("WHATSAPP_API_USER", "frigate"),
		WhatsAppAPIPassword:     getEnv("WHATSAPP_API_PASSWORD", ""),
		WhatsAppDeviceID:        getEnv("WHATSAPP_DEVICE_ID", "frigate"),
		WhatsAppRecipients:      getEnvAsSlice("WHATSAPP_RECIPIENT", nil, ","),
		WhatsAppIncludeCamera:   getEnvAsSlice("WHATSAPP_INCLUDE_CAMERA", []string{"All"}, ","),
		WhatsAppExcludeCamera:   getEnvAsSlice("WHATSAPP_EXCLUDE_CAMERA", []string{"None"}, ","),
		WhatsAppIncludeLabel:    getEnvAsSlice("WHATSAPP_INCLUDE_LABEL", []string{"All"}, ","),
		WhatsAppExcludeLabel:    getEnvAsSlice("WHATSAPP_EXCLUDE_LABEL", []string{"None"}, ","),
		WhatsAppIncludeZone:     getEnvAsSlice("WHATSAPP_INCLUDE_ZONE", []string{"All"}, ","),
		WhatsAppExcludeZone:     getEnvAsSlice("WHATSAPP_EXCLUDE_ZONE", []string{"None"}, ","),
	}
}

// Simple helper function to read an environment or return a default value
func getEnv(key string, defaultVal string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}

	return defaultVal
}

// Simple helper function to read an environment variable into integer or return a default value
func getEnvAsInt(name string, defaultVal int) int {
	valueStr := getEnv(name, "")
	if value, err := strconv.Atoi(valueStr); err == nil {
		return value
	}

	return defaultVal
}

// Simple helper function to read an environment variable into int64 or return a default value
func getEnvAsInt64(name string, defaultVal int64) int64 {
	valueStr := getEnv(name, "")
	if value, err := strconv.ParseInt(valueStr, 10, 64); err == nil {
		return value
	}

	return defaultVal
}

// Helper to read an environment variable into a bool or return default value
func getEnvAsBool(name string, defaultVal bool) bool {
	valStr := getEnv(name, "")
	if val, err := strconv.ParseBool(valStr); err == nil {
		return val
	}

	return defaultVal
}

// Helper to read an environment variable into a string slice or return default value
func getEnvAsSlice(name string, defaultVal []string, sep string) []string {
	valStr := getEnv(name, "")

	if valStr == "" {
		return defaultVal
	}

	val := strings.Split(valStr, sep)

	return val
}

// Validate checks that required configuration values are set and returns
// a slice of error messages for any missing or invalid values.
func (c *Config) Validate() []string {
	var errs []string

	if !c.TelegramEnable && !c.WhatsAppEnable {
		errs = append(errs, "nothing to send to: enable TELEGRAM_ENABLE or WHATSAPP_ENABLE")
	}
	if c.TelegramEnable && c.TelegramBotToken == "" {
		errs = append(errs, "TELEGRAM_BOT_TOKEN is required")
	}
	if c.TelegramEnable && c.TelegramChatID == 0 {
		errs = append(errs, "TELEGRAM_CHAT_ID is required (must be non-zero)")
	}
	if c.WhatsAppEnable {
		errs = append(errs, c.validateWhatsApp()...)
	}
	if c.FrigateURL == "" {
		errs = append(errs, "FRIGATE_URL is required")
	}
	if c.FrigateExternalURL == "" {
		errs = append(errs, "FRIGATE_EXTERNAL_URL is required")
	}
	if c.SleepTime < 1 {
		errs = append(errs, "SLEEP_TIME must be at least 1 second")
	}
	if c.TimeWaitSave < 0 {
		errs = append(errs, "TIME_WAIT_SAVE must be non-negative")
	}
	if c.FrigateEventLimit < 1 {
		errs = append(errs, "FRIGATE_EVENT_LIMIT must be at least 1")
	}
	if c.EventBeforeSeconds < 0 {
		errs = append(errs, "EVENT_BEFORE_SECONDS must be non-negative")
	}
	if c.StartupLookback < 0 {
		errs = append(errs, "STARTUP_LOOKBACK_SECONDS must be non-negative")
	}
	if c.EventWorkers < 1 {
		errs = append(errs, "EVENT_WORKERS must be at least 1")
	}
	if c.MediaDownloadTimeout < 1 {
		errs = append(errs, "MEDIA_DOWNLOAD_TIMEOUT must be at least 1 second")
	}
	if c.ClipRetryTimeout < 0 {
		errs = append(errs, "CLIP_RETRY_TIMEOUT must be non-negative")
	}
	if c.FFmpegThreads < 0 {
		errs = append(errs, "FFMPEG_THREADS must be non-negative (0 uses every core)")
	}
	if c.RedisTTL < 1 {
		errs = append(errs, "REDIS_TTL must be at least 1 second")
	}
	// Note: REST API without key is warned in main.go, not treated as fatal here

	return errs
}

func (c *Config) validateWhatsApp() []string {
	var errs []string
	if len(c.WhatsAppRecipients) == 0 {
		errs = append(errs, "WHATSAPP_RECIPIENT is required")
	}
	if c.WhatsAppAPIURL == "" {
		errs = append(errs, "WHATSAPP_API_URL is required")
	}
	if c.WhatsAppDeviceID == "" {
		errs = append(errs, "WHATSAPP_DEVICE_ID is required")
	}
	if c.WhatsAppCooldown < 0 {
		errs = append(errs, "WHATSAPP_COOLDOWN must be non-negative")
	}
	if c.WhatsAppMaxPerHour < 0 {
		errs = append(errs, "WHATSAPP_MAX_PER_HOUR must be non-negative (0 = no limit)")
	}
	if c.WhatsAppMaxAge < 1 {
		errs = append(errs, "WHATSAPP_MAX_AGE must be at least 1 second")
	}
	if c.WhatsAppMaxClipMB < 1 {
		errs = append(errs, "WHATSAPP_MAX_CLIP_MB must be at least 1")
	}
	return errs
}
