package frigate

import (
	"time"

	"github.com/oldtyt/frigate-telegram/internal/config"
	"github.com/oldtyt/frigate-telegram/internal/log"
)

// processStart is when the bot started. Events that ended long before it are
// history, not alerts (see endedBeforeLookback).
var processStart = time.Now()

// eventFilter decides which events are forwarded.
type eventFilter struct {
	includeCamera, excludeCamera []string
	includeLabel, excludeLabel   []string
	includeZone, excludeZone     []string
}

func newEventFilter(conf *config.Config) eventFilter {
	return eventFilter{
		includeCamera: conf.FrigateIncludeCamera,
		excludeCamera: conf.FrigateExcludeCamera,
		includeLabel:  conf.FrigateIncludeLabel,
		excludeLabel:  conf.FrigateExcludeLabel,
		// GetTagList strips punctuation from the zones of an event, so the
		// configured names need the same treatment: otherwise a zone like
		// front_porch never matches.
		includeZone: normalizeZones(conf.FrigateIncludeZone),
		excludeZone: normalizeZones(conf.FrigateExcludeZone),
	}
}

func newWhatsAppFilter(conf *config.Config) eventFilter {
	return eventFilter{
		includeCamera: conf.WhatsAppIncludeCamera,
		excludeCamera: conf.WhatsAppExcludeCamera,
		includeLabel:  conf.WhatsAppIncludeLabel,
		excludeLabel:  conf.WhatsAppExcludeLabel,
		includeZone:   normalizeZones(conf.WhatsAppIncludeZone),
		excludeZone:   normalizeZones(conf.WhatsAppExcludeZone),
	}
}

func normalizeZones(zones []string) []string {
	normalized := make([]string, len(zones))
	for i, zone := range zones {
		normalized[i] = NormalizeTagText(zone)
	}
	return normalized
}

// isDefault reports whether a list still holds only its "off" value.
func isDefault(list []string, off string) bool {
	return len(list) == 1 && list[0] == off
}

// allows reports whether an event passes every filter.
func (f eventFilter) allows(event EventStruct) bool {
	if !isDefault(f.excludeCamera, "None") && StringsContains(event.Camera, f.excludeCamera) {
		log.Debug.Println("Skipping event from exclude camera: " + event.Camera)
		return false
	}
	if !isDefault(f.includeCamera, "All") && !StringsContains(event.Camera, f.includeCamera) {
		log.Debug.Println("Skipping event from include camera: " + event.Camera)
		return false
	}
	if !isDefault(f.excludeLabel, "None") && StringsContains(event.Label, f.excludeLabel) {
		log.Debug.Println("Skipping event by exclude label: " + event.Label)
		return false
	}
	if !isDefault(f.includeLabel, "All") && !StringsContains(event.Label, f.includeLabel) {
		log.Debug.Println("Skipping event by include label: " + event.Label)
		return false
	}

	zones := GetTagList(event.Zones)
	if !isDefault(f.excludeZone, "None") {
		for _, zone := range zones {
			if StringsContains(zone, f.excludeZone) {
				log.Debug.Println("Skipping event by exclude zone: " + zone)
				return false
			}
		}
	}
	if !isDefault(f.includeZone, "All") {
		if len(zones) == 0 {
			log.Debug.Println("Skipping the event due to zero zones.")
			return false
		}
		for _, zone := range zones {
			if !StringsContains(zone, f.includeZone) {
				log.Debug.Println("Skipping event by include zone: " + zone)
				return false
			}
		}
	}
	return true
}

// endedBeforeLookback reports whether an event ended too long before the bot
// started to still be worth an alert. Without this, a new installation would
// send everything Frigate returns on the first poll. Events that end while the
// bot is running are never too old, however long Telegram or Frigate is down.
func endedBeforeLookback(event EventStruct, conf *config.Config) bool {
	if event.EndTime == 0 {
		return false
	}
	oldest := processStart.Add(-time.Duration(conf.StartupLookback) * time.Second)
	return time.Unix(int64(event.EndTime), 0).Before(oldest)
}
