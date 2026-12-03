package main

import (
	"crypto/rsa"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/polds/factory/internal/artifacts"
	"github.com/polds/factory/internal/forge/github"
	"github.com/polds/factory/internal/inference"
	"github.com/polds/factory/internal/secrets"
	"github.com/polds/factory/internal/server"
)

type processConfig struct {
	server         server.Config
	addr           string
	level          slog.Level
	secrets        []string
	secretMount    server.SecretMountSettings
	secretResolver secrets.Resolver
}

func configFromEnv(getenv func(string) string, environ []string) (processConfig, error) {
	scoped, bootstrap := scopedSecretsFrom(environ)
	hidden := make([]string, 0, 8)
	for _, grants := range scoped {
		for _, value := range grants {
			hidden = append(hidden, value)
		}
	}
	for _, value := range bootstrap {
		hidden = append(hidden, value)
	}
	hide := func(value string) {
		if len(value) >= 4 {
			hidden = append(hidden, value)
		}
	}
	hide(getenv("FACTORY_INFERENCE_OPENAI_API_KEY"))
	hide(getenv("FACTORY_API_KEY"))
	hide(getenv("FACTORY_WORKER_API_KEY"))
	if url := getenv("FACTORY_DATABASE_URL"); url != "" {
		hidden = append(hidden, url)
	}
	hide(getenv("FACTORY_GITHUB_WEBHOOK_SECRET"))
	hide(getenv("FACTORY_SLACK_BOT_TOKEN"))
	hide(getenv("FACTORY_SLACK_SIGNING_SECRET"))
	hide(getenv("FACTORY_LINEAR_API_KEY"))
	hide(getenv("FACTORY_LINEAR_WEBHOOK_SECRET"))

	appID, err := parseAppID(getenv("FACTORY_GITHUB_APP_ID"))
	if err != nil {
		return processConfig{}, err
	}
	key, err := loadAppKey(getenv("FACTORY_GITHUB_APP_PRIVATE_KEY_FILE"))
	if err != nil {
		return processConfig{}, err
	}
	mode, err := parseTokenMode(getenv("FACTORY_GITHUB_TOKEN_MODE"))
	if err != nil {
		return processConfig{}, err
	}
	if mode == "app" && (appID <= 0 || key == nil) {
		return processConfig{}, errors.New("FACTORY_GITHUB_TOKEN_MODE=app requires FACTORY_GITHUB_APP_ID and FACTORY_GITHUB_APP_PRIVATE_KEY_FILE")
	}
	if (appID > 0) != (key != nil) {
		return processConfig{}, errors.New("FACTORY_GITHUB_APP_ID and FACTORY_GITHUB_APP_PRIVATE_KEY_FILE must both be set")
	}
	retention, err := parseSetDuration("FACTORY_DELIVERY_RETENTION", getenv("FACTORY_DELIVERY_RETENTION"))
	if err != nil {
		return processConfig{}, err
	}
	catchup, err := parseSetDuration("FACTORY_SCHEDULE_CATCHUP", getenv("FACTORY_SCHEDULE_CATCHUP"))
	if err != nil {
		return processConfig{}, err
	}
	console, err := parseConsole(getenv("FACTORY_CONSOLE"))
	if err != nil {
		return processConfig{}, err
	}
	extraHeaders, err := inference.ParseExtraHeaders(getenv(inference.ExtraHeadersEnv))
	if err != nil {
		return processConfig{}, err
	}
	for _, value := range inference.Values(extraHeaders) {
		hide(value)
	}
	hide(getenv(inference.ExtraHeadersEnv))
	samplerEvery, err := parseM6Interval("FACTORY_SAMPLER_INTERVAL", getenv("FACTORY_SAMPLER_INTERVAL"))
	if err != nil {
		return processConfig{}, err
	}
	improveEvery, err := parseM6Interval("FACTORY_IMPROVEMENT_INTERVAL", getenv("FACTORY_IMPROVEMENT_INTERVAL"))
	if err != nil {
		return processConfig{}, err
	}
	reviewerLogins, err := parseReviewerLogins("FACTORY_REVIEWER_LOGINS", getenv("FACTORY_REVIEWER_LOGINS"))
	if err != nil {
		return processConfig{}, err
	}
	secretMount := server.ParseSecretMountSettings(getenv)
	resolver, err := secretMount.BuildResolver(map[string]string{})
	if err != nil {
		return processConfig{}, err
	}
	return processConfig{
		server: server.Config{
			DatabaseURL:           strings.TrimSpace(getenv("FACTORY_DATABASE_URL")),
			APIKey:                getenv("FACTORY_API_KEY"),
			WorkerAPIKey:          getenv("FACTORY_WORKER_API_KEY"),
			DefinitionPath:        strings.TrimSpace(getenv("FACTORY_DEFINITION_PATH")),
			ExternalURL:           strings.TrimSpace(getenv("FACTORY_EXTERNAL_URL")),
			TaskServerURL:         taskServerURL(getenv),
			HTTPAddr:              httpAddr(getenv),
			InferenceBaseURL:      strings.TrimSpace(getenv("FACTORY_INFERENCE_OPENAI_COMPATIBLE_BASE_URL")),
			InferenceAPIKey:       getenv("FACTORY_INFERENCE_OPENAI_API_KEY"),
			InferenceExtraHeaders: extraHeaders,
			Secrets:               map[string]string{},
			DefaultRates:          strings.TrimSpace(getenv("FACTORY_DEFAULT_INFERENCE_RATES")),
			FactorySecrets:        scoped,
			BootstrapSecrets:      bootstrap,
			BootstrapFactory:      strings.TrimSpace(getenv("FACTORY_BOOTSTRAP_FACTORY")),
			WorkerPool:            strings.TrimSpace(getenv("FACTORY_WORKER_POOL")),
			WorkerPlatform:        strings.TrimSpace(getenv("FACTORY_WORKER_PLATFORM")),
			WorkerMaxConcurrent:   atoiPositive(getenv("FACTORY_WORKER_MAX_CONCURRENT")),
			S3: artifacts.S3{
				Endpoint:  strings.TrimSpace(getenv("FACTORY_S3_ENDPOINT")),
				Bucket:    strings.TrimSpace(getenv("FACTORY_S3_BUCKET")),
				AccessKey: getenv("FACTORY_S3_ACCESS_KEY"),
				SecretKey: getenv("FACTORY_S3_SECRET_KEY"),
				Region:    s3Region(getenv),
				PathStyle: parseBoolDefault(getenv("FACTORY_S3_FORCE_PATH_STYLE"), true),
			},
			SchemasPath:                strings.TrimSpace(getenv("FACTORY_SCHEMAS_PATH")),
			DefinitionSource:           strings.TrimSpace(getenv("FACTORY_DEFINITION_SOURCE")),
			DefinitionGitURL:           strings.TrimSpace(getenv("FACTORY_DEFINITION_GIT_URL")),
			DefinitionGitRef:           strings.TrimSpace(getenv("FACTORY_DEFINITION_GIT_REF")),
			DefinitionGitSubdir:        strings.TrimSpace(getenv("FACTORY_DEFINITION_GIT_SUBDIR")),
			DefinitionGitProductionRef: strings.TrimSpace(getenv("FACTORY_DEFINITION_GIT_PRODUCTION_REF")),
			DefinitionGitInterval:      parseDuration(getenv("FACTORY_DEFINITION_GIT_INTERVAL")),
			GitHubAppID:                appID,
			GitHubAppKey:               key,
			GitHubWebhookSecret:        getenv("FACTORY_GITHUB_WEBHOOK_SECRET"),
			GitHubTokenMode:            mode,
			GitHubAPIBase:              strings.TrimSpace(getenv("FACTORY_GITHUB_API_BASE")),
			SlackBotToken:              getenv("FACTORY_SLACK_BOT_TOKEN"),
			SlackSigningSecret:         getenv("FACTORY_SLACK_SIGNING_SECRET"),
			SlackTeamID:                strings.TrimSpace(getenv("FACTORY_SLACK_TEAM_ID")),
			SlackAPIBase:               strings.TrimSpace(getenv("FACTORY_SLACK_API_BASE")),
			LinearAPIKey:               getenv("FACTORY_LINEAR_API_KEY"),
			LinearWebhookSecret:        getenv("FACTORY_LINEAR_WEBHOOK_SECRET"),
			LinearAPIBase:              strings.TrimSpace(getenv("FACTORY_LINEAR_API_BASE")),
			DeliveryRetention:          retention,
			ScheduleCatchUp:            catchup,
			Console:                    console,
			ReviewerAdmins:             splitCSV(getenv("FACTORY_REVIEWERS_ADMINS")),
			ReviewerTeam:               splitCSV(getenv("FACTORY_REVIEWERS_TEAM")),
			ReviewerLogins:             reviewerLogins,
			SamplerInterval:            samplerEvery,
			ImprovementInterval:        improveEvery,
		},
		addr:           httpAddr(getenv),
		level:          logLevel(getenv("FACTORY_LOG_LEVEL")),
		secrets:        hidden,
		secretMount:    secretMount,
		secretResolver: resolver,
	}, nil
}

func validateServe(cfg server.Config) error {
	switch {
	case strings.TrimSpace(cfg.DatabaseURL) == "":
		return errors.New("FACTORY_DATABASE_URL is required")
	case cfg.APIKey == "":
		return errors.New("FACTORY_API_KEY is required")
	case cfg.WorkerAPIKey == "":
		return errors.New("FACTORY_WORKER_API_KEY is required")
	case strings.TrimSpace(cfg.DefinitionPath) == "":
		return errors.New("FACTORY_DEFINITION_PATH is required")
	default:
		return nil
	}
}

func parseConsole(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "on":
		return "on", nil
	case "off":
		return "off", nil
	default:
		return "", errors.New("FACTORY_CONSOLE must be on or off")
	}
}

func taskServerURL(getenv func(string) string) string {
	if v := strings.TrimSpace(getenv("FACTORY_TASK_SERVER_URL")); v != "" {
		return v
	}
	return server.DefaultTaskServerURL
}

func httpAddr(getenv func(string) string) string {
	if v := strings.TrimSpace(getenv("FACTORY_HTTP_ADDR")); v != "" {
		return v
	}
	return ":8080"
}

func s3Region(getenv func(string) string) string {
	if v := strings.TrimSpace(getenv("FACTORY_S3_REGION")); v != "" {
		return v
	}
	return "us-east-1"
}

func scopedSecretsFrom(environ []string) (map[string]map[string]string, map[string]string) {
	const prefix = "FACTORY_SECRET_"
	const boot = "FACTORY_BOOTSTRAP_SECRET_"
	nameOK := regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	idOK := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,80}$`)
	scoped := map[string]map[string]string{}
	bootstrap := map[string]string{}
	for _, kv := range environ {
		key, val, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(key, boot) {
			name := strings.TrimPrefix(key, boot)
			if nameOK.MatchString(name) && !strings.Contains(name, "__") {
				bootstrap[name] = val
			}
			continue
		}
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		rest := strings.TrimPrefix(key, prefix)
		// Mount path and allowlist are configuration. They are skipped
		// before the factory id and the name are split. An unprefixed
		// FACTORY_SECRET_<NAME> is ignored: it would be readable by every
		// factory.
		switch rest {
		case "", "MOUNT_DIR", "ALLOWLIST":
			continue
		}
		factoryID, name, found := strings.Cut(rest, "__")
		if !found || strings.Contains(name, "__") || !idOK.MatchString(factoryID) || !nameOK.MatchString(name) {
			continue
		}
		if scoped[factoryID] == nil {
			scoped[factoryID] = map[string]string{}
		}
		scoped[factoryID][name] = val
	}
	return scoped, bootstrap
}

func parseBoolDefault(raw string, fallback bool) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return v
}

func parseAppID(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("FACTORY_GITHUB_APP_ID must be a positive integer")
	}
	return n, nil
}

func loadAppKey(path string) (*rsa.PrivateKey, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	key, err := github.LoadPrivateKey(path)
	if err != nil {
		return nil, errors.New("FACTORY_GITHUB_APP_PRIVATE_KEY_FILE is unreadable")
	}
	return key, nil
}

func parseTokenMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "pat":
		return "pat", nil
	case "app":
		return "app", nil
	default:
		return "", errors.New("FACTORY_GITHUB_TOKEN_MODE must be app or pat")
	}
}

func parseSetDuration(name, raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s is invalid", name)
	}
	return d, nil
}

// parseM6Interval is the sampler and improvement interval parser.
// An empty value is one minute. An invalid or non-positive value fails
// startup and names the variable. parseDuration is not used here: it
// swallows the error and returns zero.
func parseM6Interval(name, raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Minute, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s is invalid", name)
	}
	return d, nil
}

func parseReviewerLogins(name, raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		email, login, ok := strings.Cut(part, "=")
		email = strings.TrimSpace(email)
		login = strings.TrimSpace(login)
		if !ok || email == "" || login == "" {
			return nil, fmt.Errorf("%s is invalid", name)
		}
		out[email] = login
	}
	return out, nil
}

func splitCSV(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

func parseDuration(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

func atoiPositive(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func logLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
