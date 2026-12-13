package config

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os/user"
	"strconv"
	"strings"
	"time"

	"github.com/go-ini/ini"
	"github.com/google/wire"
	"github.com/rs/zerolog/log"

	// MySQL DB Driver
	_ "github.com/go-sql-driver/mysql"
	// SQLite3 DB Driver
	_ "github.com/mattn/go-sqlite3"
)

// AppVersion is the version string type
type AppVersion string

// DBDialect allows us to define constants for supported DB drivers
type DBDialect string

// LogLevel represents the log level logger should use
type LogLevel uint8

// GetVersion provides the current version of the project
func GetVersion() AppVersion {
	return "0.3.0-dev"
}

const (
	// SQLite3Dialect represents the DB Dialect for SQLite3
	SQLite3Dialect = DBDialect("sqlite3")
	// MySQLDialect represents the DB Dialect for MySQL
	MySQLDialect = DBDialect("mysql")
	// ConfigFilename is the default config file name
	ConfigFilename = "webhook-broker.cfg"
	// DefaultSystemConfigFilePath is the default system location of the configuration
	DefaultSystemConfigFilePath = "/etc/webhook-broker/" + ConfigFilename
	// DefaultCurrentDirConfigFilePath is the config file path based on current working dir
	DefaultCurrentDirConfigFilePath = ConfigFilename
	// Debug is the lowest LogLevel, will expose all logs
	Debug LogLevel = 20 + iota
	// Info is the second lowest LogLevel
	Info
	// Error is the second highest LogLevel
	Error
	// Fatal is the highest LogLevel with lowest logs
	Fatal
)

var (
	// EmptyConfigurationForError Represents the configuration instance to be
	// used when there is a configuration error during load
	EmptyConfigurationForError = &Config{}

	defaultLoadFunc = func(configFilePath string) (*ini.File, error) {
		if len(configFilePath) > 0 {
			return ini.LooseLoad([]byte(DefaultConfiguration), DefaultSystemConfigFilePath, getUserHomeDirBasedDefaultConfigFileLocation(), DefaultCurrentDirConfigFilePath, configFilePath)
		}
		return ini.LooseLoad([]byte(DefaultConfiguration), DefaultSystemConfigFilePath, getUserHomeDirBasedDefaultConfigFileLocation(), DefaultCurrentDirConfigFilePath)
	}
	loadConfiguration = defaultLoadFunc
	errDBDialect      = errors.New("DB Dialect not supported")
	// ConfigInjector sets up configuration related bindings
	ConfigInjector = wire.NewSet(GetConfigurationFromCLIConfig, wire.Bind(new(SeedDataConfig), new(*Config)), wire.Bind(new(HTTPConfig), new(*Config)), wire.Bind(new(RelationalDatabaseConfig), new(*Config)), wire.Bind(new(LogConfig), new(*Config)), wire.Bind(new(BrokerConfig), new(*Config)), wire.Bind(new(ConsumerConnectionConfig), new(*Config)), wire.Bind(new(SchedulerConfig), new(*Config)), wire.Bind(new(DLQConfig), new(*Config)), wire.Bind(new(GatewayAuthConfig), new(*Config)), wire.Bind(new(DispatchPauseConfig), new(*Config)))
)

var currentUser = user.Current

func getUserHomeDirBasedDefaultConfigFileLocation() string {
	user, err := currentUser()
	if err != nil {
		return DefaultCurrentDirConfigFilePath
	}
	return user.HomeDir + "/.webhook-broker/" + ConfigFilename
}

// Config represents the application configuration
type Config struct {
	DBDialect DBDialect
	// DBConnectionURL embeds the DB password; never serialized (the config is logged at startup)
	DBConnectionURL         string `json:"-"`
	DBConnectionMaxIdleTime time.Duration
	DBConnectionMaxLifetime time.Duration
	DBMaxIdleConnections    uint16
	DBMaxOpenConnections    uint16
	HTTPListeningAddr       string
	HTTPReadTimeout         time.Duration
	HTTPWriteTimeout        time.Duration
	LogFilename             string
	MaxFileSize             uint
	MaxBackups              uint
	MaxAge                  uint
	CompressBackupsEnabled  bool
	// SeedData carries pre-configured producer/consumer/channel tokens; never serialized (the config is logged at startup)
	SeedData                  SeedData `json:"-"`
	TokenRequestHeaderName    string
	UserAgent                 string
	ConnectionTimeout         time.Duration
	MaxMessageQueueSize       uint
	MaxWorkers                uint
	PriorityDispatcherEnabled bool
	RecoveryWorkersEnabled    bool
	RetriggerBaseEndpoint     string
	MaxRetry                  uint8
	RationalDelay             time.Duration
	RetryBackoffDelays        []time.Duration
	// DefaultConsumerMaxConcurrency applies to consumers without an override; 0 means no limit
	DefaultConsumerMaxConcurrency uint
	// ConsumerMaxConcurrencyOverrides is keyed by "channelID/consumerID" or "consumerID"
	ConsumerMaxConcurrencyOverrides map[string]uint
	LogLevel                        LogLevel
	// Message pruning configuration
	ExportPath              string
	ExportNodeName          string
	MessageRetentionDays    uint
	RemoteExportDestination RemoteMessageDestination
	RemoteExportURL         *url.URL
	RemoteFilePrefix        string
	MaxArchiveFileSizeInMB  uint
	MaxPruneRunDuration     time.Duration
	// Scheduler configuration
	SchedulerIntervalMs     uint
	MinScheduleDelayMinutes uint
	SchedulerBatchSize      uint
	// DLQ configuration
	DLQSummaryUpdateIntervalSeconds uint
	// Gateway auth configuration
	GatewayAuthMode string
	// HMACSharedSecret is a secret and is never serialized (the config is logged at startup)
	HMACSharedSecret              string `json:"-"`
	HMACTimestampToleranceSeconds uint
	AuthExemptPaths               string
	// Dispatch pause configuration; the admin token is a secret and is never serialized (the config is logged at startup)
	DispatchPauseAdminToken        string `json:"-"`
	RegistryRefreshIntervalSeconds uint
	DrainIntervalSeconds           uint
	DrainPageSize                  uint
	HandoffMode                    string
	HandoffLeaseSeconds            uint
	HandoffTimeoutSeconds          uint
	HandoffMaxAttempts             uint
	HandoffConcurrency             uint
	HandoffHighWaterMark           uint
	HandoffLocalFallbackDisabled   bool
}

// GetLogLevel returns the log level as per the configuration
func (config *Config) GetLogLevel() LogLevel {
	return config.LogLevel
}

// GetDBDialect returns the DB dialect of the configuration
func (config *Config) GetDBDialect() DBDialect {
	return config.DBDialect
}

// GetDBConnectionURL returns the DB Connection URL string
func (config *Config) GetDBConnectionURL() string {
	return config.DBConnectionURL
}

// GetDBConnectionMaxIdleTime returns the DB Connection max idle time
func (config *Config) GetDBConnectionMaxIdleTime() time.Duration {
	return config.DBConnectionMaxIdleTime
}

// GetDBConnectionMaxLifetime returns the DB Connection max lifetime
func (config *Config) GetDBConnectionMaxLifetime() time.Duration {
	return config.DBConnectionMaxLifetime
}

// GetMaxIdleDBConnections returns the maximum number of idle DB connections to retain in pool
func (config *Config) GetMaxIdleDBConnections() uint16 {
	return config.DBMaxIdleConnections
}

// GetMaxOpenDBConnections returns the maximum number of concurrent DB connections to keep open
func (config *Config) GetMaxOpenDBConnections() uint16 {
	return config.DBMaxOpenConnections
}

// GetHTTPListeningAddr retrieves the connection string to listen to
func (config *Config) GetHTTPListeningAddr() string {
	return config.HTTPListeningAddr
}

// GetHTTPReadTimeout retrieves the connection read timeout
func (config *Config) GetHTTPReadTimeout() time.Duration {
	return config.HTTPReadTimeout
}

// GetHTTPWriteTimeout retrieves the connection write timeout
func (config *Config) GetHTTPWriteTimeout() time.Duration {
	return config.HTTPWriteTimeout
}

// IsLoggerConfigAvailable checks is logger configuration is set since its optional
func (config *Config) IsLoggerConfigAvailable() bool {
	return len(config.LogFilename) > 0
}

// GetLogFilename retrieves the file name of the log
func (config *Config) GetLogFilename() string {
	return config.LogFilename
}

// GetMaxLogFileSize retrieves the max log file size before its rotated in MB
func (config *Config) GetMaxLogFileSize() uint {
	return config.MaxFileSize
}

// GetMaxLogBackups retrieves max rotated logs to retain
func (config *Config) GetMaxLogBackups() uint {
	return config.MaxBackups
}

// GetMaxAgeForALogFile retrieves maximum day to retain a rotated log file
func (config *Config) GetMaxAgeForALogFile() uint {
	return config.MaxAge
}

// IsCompressionEnabledOnLogBackups checks if log backups are compressed
func (config *Config) IsCompressionEnabledOnLogBackups() bool {
	return config.CompressBackupsEnabled
}

// GetSeedData returns the seed data configuration
func (config *Config) GetSeedData() SeedData {
	return config.SeedData
}

// GetTokenRequestHeaderName returns the Token request header to pass to the consumers
func (config *Config) GetTokenRequestHeaderName() string {
	return config.TokenRequestHeaderName
}

// GetUserAgent returns the user agent string for consumer HTTP connection
func (config *Config) GetUserAgent() string {
	return config.UserAgent
}

// GetConnectionTimeout returns the connection timeout from broker to consumer
func (config *Config) GetConnectionTimeout() time.Duration {
	return config.ConnectionTimeout
}

// GetMaxMessageQueueSize returns the maximum number of messages to be queued without being dispatched
func (config *Config) GetMaxMessageQueueSize() uint {
	return config.MaxMessageQueueSize
}

// GetMaxWorkers returns the max number of workers dispatching a message to a consumer
func (config *Config) GetMaxWorkers() uint {
	return config.MaxWorkers
}

// GetConsumerMaxConcurrency returns how many deliveries to the consumer this instance may run at
// once; 0 means no limit beyond max-workers. A "channelID/consumerID" override wins over a
// "consumerID" override, which wins over default-consumer-max-concurrency.
func (config *Config) GetConsumerMaxConcurrency(channelID, consumerID string) uint {
	if limit, ok := config.ConsumerMaxConcurrencyOverrides[channelID+"/"+consumerID]; ok {
		return limit
	}
	if limit, ok := config.ConsumerMaxConcurrencyOverrides[consumerID]; ok {
		return limit
	}
	return config.DefaultConsumerMaxConcurrency
}

// IsPriorityDispatcherEnabled returns whether priority will be respected during dispatching from queue
func (config *Config) IsPriorityDispatcherEnabled() bool {
	return config.PriorityDispatcherEnabled
}

// LogSafeCopy returns a shallow copy of the configuration that is safe to serialize into logs:
// credentials embedded in RetriggerBaseEndpoint are masked.
func (config *Config) LogSafeCopy() *Config {
	safe := *config
	if safe.RetriggerBaseEndpoint != "" {
		if parsed, err := url.Parse(safe.RetriggerBaseEndpoint); err == nil {
			safe.RetriggerBaseEndpoint = parsed.Redacted()
		} else {
			// parse errors can echo the raw value
			safe.RetriggerBaseEndpoint = "<unparseable>"
		}
	}
	return &safe
}

// GetRetriggerBaseEndpoint returns the URL to the load balanced endpoint for the broker for retriggering jobs
func (config *Config) GetRetriggerBaseEndpoint() string {
	return config.RetriggerBaseEndpoint
}

// GetMaxRetry returns the maximum number of attempts for delivering a message to a consumer
func (config *Config) GetMaxRetry() uint8 {
	return config.MaxRetry
}

// GetRationalDelay returns how long to wait before retriggering, i.e., what is the addition to picking up messages in fail-safe process.
func (config *Config) GetRationalDelay() time.Duration {
	return config.RationalDelay
}

// GetRetryBackoffDelays returns the delay steps in retrying delivery; retry will be the index and if index is greater than size use the last value times retry-attempt
func (config *Config) GetRetryBackoffDelays() []time.Duration {
	return config.RetryBackoffDelays
}

// IsRecoveryWorkersEnabled retrieves whether the recovery worker should be enabled or not
func (config *Config) IsRecoveryWorkersEnabled() bool {
	return config.RecoveryWorkersEnabled
}

// IsPruningEnabled returns true if message pruning is enabled.
func (config *Config) IsPruningEnabled() bool {
	return len(config.ExportNodeName) > 0 && config.MessageRetentionDays > 0
}

// GetExportPath returns the local filesystem path where messages will be exported before being uploaded.
func (config *Config) GetExportPath() string {
	return config.ExportPath
}

// GetExportNodeName returns a prefix to be added to the exported file name.
func (config *Config) GetExportNodeName() string {
	return config.ExportNodeName
}

// GetMessageRetentionDays returns the number of days to retain messages for which all jobs have completed.
func (config *Config) GetMessageRetentionDays() uint {
	return config.MessageRetentionDays
}

// GetRemoteExportDestination returns the remote destination for exported messages (e.g., "s3" or "gcs").
func (config *Config) GetRemoteExportDestination() RemoteMessageDestination {
	return config.RemoteExportDestination
}

// GetRemoteExportURL returns the root URL for the remote export destination (e.g., S3 bucket URL or GCS bucket URL).
func (config *Config) GetRemoteExportURL() *url.URL {
	return config.RemoteExportURL
}

func (config *Config) GetRemoteFilePrefix() string {
	return config.RemoteFilePrefix
}

func (config *Config) GetMaxArchiveFileSizeInMB() uint {
	return config.MaxArchiveFileSizeInMB
}

// GetMaxRunDuration returns the wall-clock budget for a single prune run; zero means unlimited.
func (config *Config) GetMaxRunDuration() time.Duration {
	return config.MaxPruneRunDuration
}

// func (config *Config) () {}

// GetAutoConfiguration gets configuration from default config and system defined path chain of
// /etc/webhook-broker/webhook-broker.cfg, {USER_HOME}/.webhook-broker/webhook-broker.cfg, webhook-broker.cfg (current dir)
func GetAutoConfiguration() (*Config, error) {
	return GetConfiguration("")
}

// GetConfigurationFromCLIConfig from CLIConfig.
func GetConfigurationFromCLIConfig(cliConfig *CLIConfig) (*Config, error) {
	if len(cliConfig.ConfigPath) > 0 {
		return GetConfiguration(cliConfig.ConfigPath)
	}
	return GetAutoConfiguration()
}

// GetConfiguration gets the current state of application configuration
func GetConfiguration(configFilePath string) (*Config, error) {
	cfg, err := loadConfiguration(configFilePath)
	if err != nil {
		return EmptyConfigurationForError, err
	}
	return GetConfigurationFromParseConfig(cfg)
}

// GetConfigurationFromParseConfig returns configuration from parsed configuration
func GetConfigurationFromParseConfig(cfg *ini.File) (*Config, error) {
	configuration := &Config{}
	setupStorageConfiguration(cfg, configuration)
	setupHTTPConfiguration(cfg, configuration)
	setupLogConfiguration(cfg, configuration)
	setupSeedDataConfiguration(cfg, configuration)
	setupConsumerConnectionConfiguration(cfg, configuration)
	setupBrokerConfiguration(cfg, configuration)
	setupMessagePruningConfiguration(cfg, configuration)
	setupSchedulerConfiguration(cfg, configuration)
	setupDLQConfiguration(cfg, configuration)
	setupGatewayAuthConfiguration(cfg, configuration)
	setupDispatchPauseConfiguration(cfg, configuration)
	if validationErr := validateConfigurationState(configuration); validationErr != nil {
		return EmptyConfigurationForError, validationErr
	}
	return configuration, nil
}

func validateConfigurationState(configuration *Config) error {
	// Validate gateway auth configuration first (before port/DB checks)
	if configuration.GatewayAuthMode == "hmac" {
		if len(configuration.HMACSharedSecret) == 0 {
			return errors.New("gateway-auth: hmac-shared-secret is required when mode=hmac")
		}
		if _, err := base64.StdEncoding.DecodeString(configuration.HMACSharedSecret); err != nil {
			return fmt.Errorf("gateway-auth: hmac-shared-secret is not valid base64: %w", err)
		}
	} else if configuration.GatewayAuthMode != "none" && configuration.GatewayAuthMode != "" {
		return fmt.Errorf("gateway-auth: unsupported mode %q (must be \"none\" or \"hmac\")", configuration.GatewayAuthMode)
	}
	if len(configuration.TokenRequestHeaderName) <= 0 {
		configuration.TokenRequestHeaderName = "X-Broker-Consumer-Token"
	}
	if len(configuration.UserAgent) <= 0 {
		configuration.UserAgent = "Webhook Message Broker"
	}
	if len(configuration.HTTPListeningAddr) <= 0 {
		configuration.HTTPListeningAddr = ":8080"
	}
	// Check pruning configuration validation state
	if configuration.IsPruningEnabled() {
		validDest := true
		if len(configuration.GetRemoteExportDestination()) > 0 && configuration.GetRemoteExportDestination() != RemoteMessageDestinationGCS && configuration.GetRemoteExportDestination() != RemoteMessageDestinationS3 {
			validDest = false
		}
		if !validDest {
			return errors.New("remote export destination is not valid")
		}
		if len(configuration.GetRemoteExportDestination()) <= 0 && configuration.GetRemoteExportURL() != nil {
			return errors.New("no remote destination set for remote export URL")
		}
		if len(configuration.GetRemoteExportDestination()) > 0 && configuration.GetRemoteExportURL() == nil {
			return errors.New("missing valid remote export URL")
		}
	}
	// Check Listener Address port is open
	ln, netErr := net.Listen("tcp", configuration.HTTPListeningAddr)
	if netErr != nil {
		return netErr
	}
	defer ln.Close()
	// Check DB Connection is valid
	var ping func(*sql.DB) error
	switch configuration.DBDialect {
	case SQLite3Dialect:
		ping = pingSqlite3
	case MySQLDialect:
		ping = pingMysql
	default:
		return errDBDialect
	}
	db, dbConnectionErr := sql.Open(string(configuration.DBDialect), configuration.DBConnectionURL)
	if dbConnectionErr != nil {
		return dbConnectionErr
	}
	defer db.Close()
	db.SetConnMaxLifetime(configuration.DBConnectionMaxLifetime)
	db.SetMaxIdleConns(int(configuration.DBMaxIdleConnections))
	db.SetMaxOpenConns(int(configuration.DBMaxOpenConnections))
	db.SetConnMaxIdleTime(configuration.DBConnectionMaxIdleTime)
	var typicalErr error
	dbErr := ping(db)
	if dbErr != nil {
		typicalErr = dbErr
	}
	if typicalErr == nil {
		// Check retrigger endpoint is a valid Absolute URL
		retriggerEndpoint, endpointErr := url.Parse(configuration.RetriggerBaseEndpoint)
		if endpointErr != nil {
			typicalErr = endpointErr
		} else if !retriggerEndpoint.IsAbs() {
			typicalErr = errors.New("retrigger base endpoint is not in absolute URL form")
		}
	}
	return typicalErr
}

var (
	pingSqlite3 = func(db *sql.DB) error {
		rows, queryErr := db.Query("SELECT name FROM sqlite_master WHERE type='table'")
		if queryErr != nil {
			return queryErr
		}
		defer rows.Close()
		return nil
	}

	pingMysql = func(db *sql.DB) error {
		rows, queryErr := db.Query("SHOW Tables")
		if queryErr != nil {
			return queryErr
		}
		defer rows.Close()
		return nil
	}
)

func setupStorageConfiguration(cfg *ini.File, configuration *Config) {
	dbSection, _ := cfg.GetSection("rdbms")
	dbDialect, _ := dbSection.GetKey("dialect")
	dbConnection, _ := dbSection.GetKey("connection-url")
	dbMaxIdleTimeInSec, _ := dbSection.GetKey("connxn-max-idle-time-seconds")
	dbMaxLifetimeInSec, _ := dbSection.GetKey("connxn-max-lifetime-seconds")
	dbMaxIdleConnections, _ := dbSection.GetKey("max-idle-connxns")
	dbMaxOpenConnections, _ := dbSection.GetKey("max-open-connxns")
	configuration.DBDialect = DBDialect(dbDialect.String())
	configuration.DBConnectionURL = dbConnection.String()
	configuration.DBConnectionMaxIdleTime = time.Duration(dbMaxIdleTimeInSec.MustUint(0)) * time.Second
	configuration.DBConnectionMaxLifetime = time.Duration(dbMaxLifetimeInSec.MustUint(0)) * time.Second
	configuration.DBMaxIdleConnections = uint16(dbMaxIdleConnections.MustUint(10))
	configuration.DBMaxOpenConnections = uint16(dbMaxOpenConnections.MustUint(50))
}

func setupHTTPConfiguration(cfg *ini.File, configuration *Config) {
	httpSection, _ := cfg.GetSection("http")
	httpListener, _ := httpSection.GetKey("listener")
	httpReadTimeout, _ := httpSection.GetKey("read-timeout")
	httpWriteTimeout, _ := httpSection.GetKey("write-timeout")
	configuration.HTTPListeningAddr = httpListener.String()
	configuration.HTTPReadTimeout = time.Duration(httpReadTimeout.MustUint(180)) * time.Second
	configuration.HTTPWriteTimeout = time.Duration(httpWriteTimeout.MustUint(180)) * time.Second
}

func setupLogConfiguration(cfg *ini.File, configuration *Config) {
	logSection, _ := cfg.GetSection("log")
	logFilenameKey, _ := logSection.GetKey("filename")
	maxFileSizeKey, _ := logSection.GetKey("max-file-size-in-mb")
	maxBackupsKey, _ := logSection.GetKey("max-backups")
	maxAgeKey, _ := logSection.GetKey("max-age-in-days")
	compressEnabledKey, _ := logSection.GetKey("compress-backups")
	configuration.LogFilename = logFilenameKey.String()
	configuration.MaxFileSize = maxFileSizeKey.MustUint(50)
	configuration.MaxBackups = maxBackupsKey.MustUint(1)
	configuration.MaxAge = maxAgeKey.MustUint(30)
	configuration.CompressBackupsEnabled = compressEnabledKey.MustBool(false)
	logLevelKey, _ := logSection.GetKey("log-level")
	var logLevel LogLevel
	switch logLevelKey.MustString("info") {
	case "fatal":
		logLevel = Fatal
	case "error":
		logLevel = Error
	case "debug":
		logLevel = Debug
	default:
		logLevel = Info
	}
	configuration.LogLevel = logLevel
}

func setupMessagePruningConfiguration(cfg *ini.File, configuration *Config) {
	pruneSection, err := cfg.GetSection("prune")
	if err != nil {
		return
	}
	configuration.ExportNodeName = pruneSection.Key("export-node-name").MustString("")
	configuration.MessageRetentionDays = pruneSection.Key("message-retention-days").MustUint(0)
	configuration.RemoteExportDestination = RemoteMessageDestination(pruneSection.Key("remote-export-destination").MustString(""))
	remoteExportURLStr := pruneSection.Key("remote-export-url").MustString("")
	if len(remoteExportURLStr) > 0 {
		if remoteExportURL, err := url.Parse(remoteExportURLStr); err == nil {
			if remoteExportURL.IsAbs() {
				configuration.RemoteExportURL = remoteExportURL
			}
		}
	}
	configuration.ExportPath = pruneSection.Key("export-path").MustString("")
	configuration.RemoteFilePrefix = pruneSection.Key("remote-file-prefix").MustString("")
	configuration.MaxArchiveFileSizeInMB = pruneSection.Key("max-archive-file-size-in-mb").MustUint(100)
	configuration.MaxPruneRunDuration = time.Duration(pruneSection.Key("max-run-duration-seconds").MustUint(0)) * time.Second
}

func setupSeedDataConfiguration(cfg *ini.File, configuration *Config) {
	seedData := SeedData{}

	initialChannels, _ := cfg.GetSection("initial-channels")
	initialChannelTokens, _ := cfg.GetSection("initial-channel-tokens")
	seedChannelsAsProducers := parseProducers(initialChannels, initialChannelTokens)
	seedChannels := make([]SeedChannel, len(seedChannelsAsProducers))
	for index, producer := range seedChannelsAsProducers {
		seedChannels[index] = SeedChannel(producer)
	}
	seedData.Channels = seedChannels

	initialProducers, _ := cfg.GetSection("initial-producers")
	initialProducerTokens, _ := cfg.GetSection("initial-producer-tokens")
	seedProducers := parseProducers(initialProducers, initialProducerTokens)
	seedData.Producers = seedProducers

	seedData.Consumers = parseConsumers(cfg, seedChannels)

	var buf bytes.Buffer
	json.NewEncoder(&buf).Encode(seedData)
	hashCalculator := sha256.New()
	seedData.DataHash = base64.StdEncoding.EncodeToString(hashCalculator.Sum(buf.Bytes()))

	configuration.SeedData = seedData
}

func parseConsumers(cfg *ini.File, seedChannels []SeedChannel) []SeedConsumer {
	initialConsumers, _ := cfg.GetSection("initial-consumers")
	seedConsumers := make([]SeedConsumer, 0, len(initialConsumers.Keys()))
	for _, consumer := range initialConsumers.Keys() {
		consumerSection, consumerSectionErr := cfg.GetSection(consumer.Name())
		if consumerSectionErr != nil {
			continue
		}
		channel, channelErr := getChannelForConsumer(consumerSection, seedChannels)
		if channelErr != nil {
			continue
		}
		consumerType, err := getConsumerType(consumerSection)
		if err != nil {
			continue
		}
		seedConsumer := SeedConsumer{
			SeedProducer: SeedProducer{ID: consumer.Name(), Name: consumer.Name()},
			Channel:      channel,
			Type:         consumerType,
		}
		token, tokenErr := consumerSection.GetKey("token")
		if tokenErr == nil {
			seedConsumer.Token = token.MustString("")
		}
		callbackURL := consumer.MustString("")
		consumerCallbackURL, urlErr := url.Parse(callbackURL)
		if urlErr == nil && consumerCallbackURL.IsAbs() {
			seedConsumer.CallbackURL = consumerCallbackURL
			seedConsumers = append(seedConsumers, seedConsumer)
		}
	}
	return seedConsumers
}

func getChannelForConsumer(consumerSection *ini.Section, seedChannels []SeedChannel) (string, error) {
	channelKey, channelsErr := consumerSection.GetKey("channel")
	if channelsErr != nil {
		return "", channelsErr
	}
	channel := channelKey.MustString("")
	for _, seedChannel := range seedChannels {
		if channel == seedChannel.ID {
			return channel, nil
		}
	}
	return channel, sql.ErrNoRows
}

func getConsumerType(consumerSection *ini.Section) (string, error) {
	consumerType := consumerSection.Key("type").MustString("")
	switch consumerType {
	case PushConsumerStr, PullConsumerStr:
		return consumerType, nil
	case "":
		return PushConsumerStr, nil
	default:
		return "", fmt.Errorf("invalid consumer type %v", consumerType)
	}
}

func parseProducers(initialProducers *ini.Section, initialProducerTokens *ini.Section) []SeedProducer {
	seedProducers := make([]SeedProducer, len(initialProducers.Keys()))
	for prodIndex, channel := range initialProducers.Keys() {
		token, tokenErr := initialProducerTokens.GetKey(channel.Name())
		seedProducer := SeedProducer{ID: channel.Name(), Name: channel.MustString("")}
		if tokenErr == nil {
			seedProducer.Token = token.MustString("")
		}
		seedProducers[prodIndex] = seedProducer
	}
	return seedProducers
}

func setupConsumerConnectionConfiguration(cfg *ini.File, configuration *Config) {
	consumerConnection, _ := cfg.GetSection("consumer-connection")
	tokenHeaderName, _ := consumerConnection.GetKey("token-header-name")
	userAgent, _ := consumerConnection.GetKey("user-agent")
	connectionTimeoutInSecs, _ := consumerConnection.GetKey("connection-timeout-in-seconds")
	configuration.TokenRequestHeaderName = tokenHeaderName.MustString("")
	configuration.UserAgent = userAgent.MustString("")
	configuration.ConnectionTimeout = time.Duration(connectionTimeoutInSecs.MustUint(60)) * time.Second
}

func setupBrokerConfiguration(cfg *ini.File, configuration *Config) {
	broker, _ := cfg.GetSection("broker")
	maxMsgQueueSize, _ := broker.GetKey("max-message-queue-size")
	maxWorkers, _ := broker.GetKey("max-workers")
	priorityDispatcher, _ := broker.GetKey("priority-dispatcher-enabled")
	recoveryWorkersEnabled, _ := broker.GetKey("recovery-workers-enabled")
	retriggerBaseEndpoint, _ := broker.GetKey("retrigger-base-endpoint")
	maxRetry, _ := broker.GetKey("max-retry")
	rationalDelayInSecs, _ := broker.GetKey("rational-delay-in-seconds")
	retryBackoffDelayInSecs, _ := broker.GetKey("retry-backoff-delays-in-seconds")
	configuration.MaxMessageQueueSize = maxMsgQueueSize.MustUint(100000)
	configuration.MaxWorkers = maxWorkers.MustUint(100)
	configuration.PriorityDispatcherEnabled = priorityDispatcher.MustBool(false)
	configuration.RecoveryWorkersEnabled = recoveryWorkersEnabled.MustBool(true)
	configuration.RetriggerBaseEndpoint = retriggerBaseEndpoint.MustString("")
	configuration.MaxRetry = uint8(maxRetry.MustUint(10))
	configuration.RationalDelay = time.Duration(rationalDelayInSecs.MustUint(30)) * time.Second
	backoffDelayStrings := strings.Split(retryBackoffDelayInSecs.MustString("15"), ",")
	var backoffDelays []time.Duration = make([]time.Duration, 0, len(backoffDelayStrings))
	for _, backoffDelayString := range backoffDelayStrings {
		parsedBackoff, backoffParseErr := strconv.ParseUint(backoffDelayString, 10, 32)
		if backoffParseErr != nil {
			parsedBackoff = 15
		}
		backoffDelays = append(backoffDelays, time.Duration(parsedBackoff)*time.Second)
	}
	configuration.RetryBackoffDelays = backoffDelays
	configuration.DefaultConsumerMaxConcurrency = parseDefaultConsumerMaxConcurrency(broker.Key("default-consumer-max-concurrency"))
	configuration.ConsumerMaxConcurrencyOverrides = parseConsumerMaxConcurrencyOverrides(cfg)
}

func parseDefaultConsumerMaxConcurrency(key *ini.Key) uint {
	if key.Value() == "" {
		return 0
	}
	limit, err := key.Uint()
	if err != nil {
		log.Warn().Str("value", key.Value()).Msg("ignoring default-consumer-max-concurrency: value is not a non-negative integer, so consumers have no limit")
		return 0
	}
	return limit
}

func parseConsumerMaxConcurrencyOverrides(cfg *ini.File) map[string]uint {
	overrides := make(map[string]uint)
	section, err := cfg.GetSection("consumer-max-concurrency")
	if err != nil {
		return overrides
	}
	for _, key := range section.Keys() {
		limit, parseErr := key.Uint()
		if parseErr != nil {
			log.Warn().Str("key", key.Name()).Str("value", key.Value()).Msg("ignoring [consumer-max-concurrency] entry: value is not a non-negative integer")
			continue
		}
		overrides[key.Name()] = limit
	}
	return overrides
}

func setupDLQConfiguration(cfg *ini.File, configuration *Config) {
	dlqSection, err := cfg.GetSection("dlq")
	if err != nil {
		return
	}
	configuration.DLQSummaryUpdateIntervalSeconds = dlqSection.Key("summary-update-interval-seconds").MustUint(DefaultDLQSummaryUpdateIntervalSeconds)
}

func setupGatewayAuthConfiguration(cfg *ini.File, configuration *Config) {
	gatewayAuthSection, err := cfg.GetSection("gateway-auth")
	if err != nil {
		return
	}
	configuration.GatewayAuthMode = gatewayAuthSection.Key("mode").MustString(DefaultGatewayAuthMode)
	configuration.HMACSharedSecret = gatewayAuthSection.Key("hmac-shared-secret").MustString("")
	configuration.HMACTimestampToleranceSeconds = gatewayAuthSection.Key("hmac-timestamp-tolerance-seconds").MustUint(DefaultHMACTimestampToleranceSeconds)
	configuration.AuthExemptPaths = gatewayAuthSection.Key("auth-exempt-paths").MustString(DefaultAuthExemptPaths)
}

func setupSchedulerConfiguration(cfg *ini.File, configuration *Config) {
	schedulerSection, err := cfg.GetSection("scheduler")
	if err != nil {
		return
	}
	schedulerIntervalMs := schedulerSection.Key("scheduler-interval-ms").MustUint(DefaultSchedulerIntervalMs)
	minScheduleDelayMinutes := schedulerSection.Key("min-schedule-delay-minutes").MustUint(DefaultMinScheduleDelayMinutes)
	schedulerBatchSize := schedulerSection.Key("scheduler-batch-size").MustUint(uint(DefaultSchedulerBatchSize))

	configuration.SchedulerIntervalMs = schedulerIntervalMs
	configuration.MinScheduleDelayMinutes = minScheduleDelayMinutes
	configuration.SchedulerBatchSize = schedulerBatchSize
}
