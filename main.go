package main

import (
	"context"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/oldtyt/frigate-telegram/internal/config"
	"github.com/oldtyt/frigate-telegram/internal/frigate"
	"github.com/oldtyt/frigate-telegram/internal/log"
	"github.com/oldtyt/frigate-telegram/internal/redis"
	"github.com/oldtyt/frigate-telegram/internal/restapi"
	"github.com/oldtyt/frigate-telegram/internal/telegram"
)

func main() {
	// Initializing logger
	log.LogFunc()
	// Get config
	conf := config.New()

	// Validate configuration before starting
	if errs := conf.Validate(); len(errs) > 0 {
		for _, e := range errs {
			log.Error.Println("Configuration error: " + e)
		}
		log.Error.Fatalln("Exiting due to configuration errors.")
	}
	if conf.RestAPIEnable && conf.RestAPIKey == "" {
		log.Warn.Println("REST API enabled without REST_API_KEY — API will be unauthenticated!")
	}

	if conf.EventBeforeSeconds > 0 {
		log.Warn.Printf("EVENT_BEFORE_SECONDS=%d holds every alert back until %d seconds after the event started. Set it to 0 for the fastest alerts.",
			conf.EventBeforeSeconds, conf.EventBeforeSeconds)
	}

	// Prepare startup msg
	startupMsg := "Starting frigate-telegram. "
	startupMsg += "Frigate URL: " + conf.FrigateURL
	log.Info.Println(startupMsg)

	// Set up signal handling for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		log.Info.Printf("Received signal %v, shutting down gracefully...", sig)
		cancel()
	}()

	if conf.RestAPIEnable {
		go restapi.RunServer(conf)
	}

	FrigateEventsURL := conf.FrigateURL + "/api/events"

	// bot stays nil when Telegram is off.
	var bot *tgbotapi.BotAPI
	if conf.TelegramEnable {
		bot = startTelegram(ctx, conf, startupMsg, FrigateEventsURL)
	}

	var whatsApp *frigate.WhatsApp
	if conf.WhatsAppEnable {
		var err error
		whatsApp, err = frigate.NewWhatsApp(conf, bot)
		if err != nil {
			log.Error.Fatalln("Configuration error: " + err.Error())
		}
		whatsApp.StartWorker(ctx)
		log.Info.Println("WhatsApp alerts enabled, gateway: " + conf.WhatsAppAPIURL)
	}

	// Starting loop for getting events from Frigate
	for {
		if redis.GetStateSendEvent() {
			if redis.IsRedisHealthy() {
				events := frigate.GetEvents(ctx, FrigateEventsURL, bot, true)
				if bot != nil {
					frigate.ParseEvents(events, bot, false)
				}
				if whatsApp != nil {
					whatsApp.QueueEvents(ctx, events)
				}
			} else {
				log.Debug.Println("Redis circuit breaker open — skipping event processing")
			}
		} else {
			log.Debug.Println("Skipping send events.")
		}

		// Wait for the next poll, but stop right away on shutdown: Docker
		// kills the container 10s after SIGTERM, which is shorter than a
		// typical SLEEP_TIME.
		log.Debug.Println("Sleeping for " + strconv.Itoa(conf.SleepTime) + " seconds.")
		select {
		case <-ctx.Done():
			log.Info.Println("Shutdown: stopping event polling loop.")
			if bot == nil {
				return
			}
			shutdownMsg := "frigate-telegram shutting down."
			if _, err := bot.Send(tgbotapi.NewMessage(conf.TelegramChatID, shutdownMsg)); err != nil {
				log.Error.Println("Error sending shutdown message: " + err.Error())
			}
			return
		case <-time.After(time.Duration(conf.SleepTime) * time.Second):
		}
	}
}

// startTelegram connects the bot and starts everything that belongs to it.
func startTelegram(ctx context.Context, conf *config.Config, startupMsg string, eventsURL string) *tgbotapi.BotAPI {
	bot, err := telegram.NewBot(conf.TelegramBotToken)
	if err != nil {
		log.Error.Fatalln("Error initializing telegram bot: " + err.Error())
	}
	bot.Debug = conf.Debug
	log.Info.Println("Authorized on account " + bot.Self.UserName)

	// Send startup msg.
	if _, err := bot.Send(tgbotapi.NewMessage(conf.TelegramChatID, startupMsg)); err != nil {
		log.Error.Println(err.Error())
	}

	// Starting ping command handler (healthcheck)
	go telegram.ChatBot(bot, conf)

	// Starting workers that send queued events to Telegram
	frigate.StartEventWorkers(ctx, bot, conf.EventWorkers)

	if conf.SendTextEvent {
		go frigate.NotifyEvents(bot, eventsURL, ctx)
	}
	return bot
}
