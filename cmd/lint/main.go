package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/client9/gospell"

	"github.com/confluentinc/cli/v4/internal"
	"github.com/confluentinc/cli/v4/pkg/config"
	"github.com/confluentinc/cli/v4/pkg/linter"
	pversion "github.com/confluentinc/cli/v4/pkg/version"
	testserver "github.com/confluentinc/cli/v4/test/test-server"
)

var commandRules = []linter.CommandRule{
	// Hard Requirements
	linter.RequireLowerCase("Use"),
	linter.RequireRealWords("Use", '-'),
	linter.Filter(linter.RequireSingular("Name"),
		linter.ExcludeCommandContains("local services"),
		linter.ExcludeCommand("kafka client-config create nodejs")),

	linter.Filter(linter.RequireCapitalizeProperNouns("Short", properNouns),
		linter.ExcludeCommand("local current"),
		linter.ExcludeCommandContains("usm connect-cluster"),
		linter.ExcludeCommandContains("usm kafka-cluster"),
	),
	linter.RequireEndWithPunctuation("Short", false),
	linter.Filter(linter.RequireNotTitleCase("Short", properNouns)),
	linter.RequireStartWithCapital("Short"),

	linter.Filter(linter.RequireEndWithPunctuation("Long", true), linter.ExcludeCommand("prompt")),
	linter.Filter(linter.RequireCapitalizeProperNouns("Long", properNouns),
		linter.ExcludeCommand("plugin"),
		linter.ExcludeCommand("completion"),
		linter.ExcludeCommandContains("kafka client-config create"),
		linter.ExcludeCommandContains("local services kafka start"),
		linter.ExcludeCommand("local current"),
		linter.ExcludeCommandContains("flink endpoint"),
		linter.ExcludeCommand("switchover endpoint create"),
		linter.ExcludeCommandContains("kafka cluster")),
	linter.RequireStartWithCapital("Long"),

	linter.RequireListRequiredFlagsFirst(),
	linter.Filter(linter.RequireValidExamples(),
		linter.ExcludeCommand("connect custom-plugin version create"),
		linter.ExcludeCommand("connect custom-plugin version update"),
		linter.ExcludeCommand("pipeline update"),
		linter.ExcludeCommand("flink statement update"),
		linter.ExcludeCommand("flink materialized-table update"),
		linter.ExcludeCommand("kafka cluster update"),
		linter.ExcludeCommand("endpoint endpoint list")), //nolint:dupword

	// Soft Requirements
	linter.Filter(linter.RequireLengthBetween("Short", 10, 60),
		linter.ExcludeCommand("audit-log config edit"),
		linter.ExcludeCommand("audit-log config update")),
}

var flagRules = []linter.FlagRule{
	// Hard Requirements
	linter.FlagFilter(linter.RequireFlagKebabCase, linter.ExcludeFlag("producer.config", "consumer.config")),
	linter.RequireFlagRealWords('-'),
	linter.FlagFilter(linter.RequireFlagCharacters('-'), linter.ExcludeFlag("consumer.config", "producer.config")),
	linter.FlagFilter(linter.RequireStringSlicePrefix, linter.ExcludeFlag("property")),

	linter.FlagFilter(linter.RequireFlagUsageMessage, linter.ExcludeFlag("key-deserializer", "value-deserializer")),
	linter.RequireFlagUsageRealWords(properNouns),
	linter.RequireFlagUsageCapitalized(properNouns),
	linter.FlagFilter(
		linter.RequireFlagUsageEndWithPunctuation,
		linter.ExcludeFlag(
			"batch-size",
			"config",
			"enable-systest-events",
			"formatter",
			"isolation-level",
			"key-deserializer",
			"line-reader",
			"max-block-ms",
			"max-memory-bytes",
			"max-partition-memory-bytes",
			"message-send-max-retries",
			"metadata-expiry-ms",
			"offset",
			"property",
			"request-required-acks",
			"request-timeout-ms",
			"retry-backoff-ms",
			"socket-buffer-size",
			"timeout",
			"value-deserializer",
			"value-format",
		),
	),

	// Soft Requirements
	linter.FlagFilter(
		linter.RequireFlagNameLength(2, 20),
		linter.ExcludeFlag(
			"accepted-environments",
			"add-operation-groups",
			"azure-subscription",
			"certificate-authority-path",
			"certificate-chain-filename",
			"compute-pool-defaults",
			"confluent-platform-kafka-cluster",
			"destination-api-key",
			"destination-api-secret",
			"destination-bootstrap-server",
			"destination-cluster",
			"enable-systest-events",
			"encrypted-key-material",
			"iceberg-format-version",
			"include-parent-scopes",
			"max-partition-memory-bytes",
			"message-send-max-retries",
			"metadata-column-naming-scheme",
			"private-link-access-point",
			"record-failure-strategy",
			"remote-api-key",
			"remote-api-secret",
			"remote-bootstrap-server",
			"remote-cluster",
			"remove-operation-groups",
			"request-required-acks",
			"require-crl-on-client-certificate",
			"schema-registry-api-key",
			"schema-registry-api-secret",
			"schema-registry-cluster",
			"schema-registry-context",
			"schema-registry-endpoint",
			"schema-registry-subjects",
			"skip-message-on-error",
			"source-bootstrap-server",
			"update-schema-registry",
			"worker-configurations",
			"distribution-bucket-count",
		),
	),
	linter.FlagFilter(
		linter.RequireFlagDelimiter('-', 2),
		linter.ExcludeFlag(
			"aws-ram-share-arn",
			"confluent-platform-kafka-cluster",
			"max-partition-memory-bytes",
			"message-send-max-retries",
			"metadata-column-naming-scheme",
			"private-link-access-point",
			"require-crl-on-client-certificate",
			"schema-registry-api-key",
			"schema-registry-api-secret",
			"skip-message-on-error",
			"distributed-by-column-names",
		),
	),
}

// properNouns are words that don't obey normal capitalization rules.
// Alphabetical except where longer strings must precede their substrings
// (e.g., "Confluent Cloud" before "Confluent") because requireNotTitleCaseHelper
// strips these sequentially via strings.ReplaceAll — shorter matches first would
// leave orphaned words (e.g., "Cloud") that get flagged as title case violations.
var properNouns = []string{
	"ACLs",
	"AI",
	"Alertmanager",
	"Apache",
	"AsyncAPI",
	"Async",
	"Avro",
	"BigLake",
	"C#",
	"C/C++",
	"CFU",
	"CIDR",
	"Clients",
	"Clojure",
	"Cloud Notifications",
	"Confluent Cloud",
	"Confluent Inference Budget",
	"Confluent Local",
	"Confluent Platform",
	"Confluent",
	"Connect",
	"Control Center",
	"CRL",
	"Configuration Control",
	"Custom Connect Plugin",
	"Data Encryption Key",
	"Databricks",
	"DEK",
	"Endpoint",
	"Flink",
	"Go",
	"Groovy",
	"Java",
	"Kafka",
	"KEK",
	"Key Encryption Key",
	"Kotlin",
	"KRaft Controller",
	"Ktor",
	"Kubernetes",
	"ksqlDB Server",
	"ksqlDB",
	"Lightning Tables",
	"Metastore",
	"Node.js",
	"Organization",
	"Prometheus",
	"Python",
	"Real Time Context Engine",
	"Ruby",
	"Rust",
	"Scala",
	"Schema Registry",
	"Spring Boot",
	"Stream Designer",
	"Tableflow",
	"Unified Stream Manager",
	"USM",
	"Webhook",
	"ZooKeeper™",
	// cli-tfgen:lint-properNouns — DO NOT REMOVE (verified by TestCliTfgenMarkers)
}

// vocabWords are words that don't appear in the US dictionary, but are Confluent-related words.
var vocabWords = []string{
	"24h",
	"30d",
	"7d",
	"a2a",
	"ack",
	"acks",
	"acl",
	"acls",
	"ai",
	"alertmanager",
	"anthropic",
	"apac",
	"api",
	"apis",
	"arn",
	"asyncapi",
	"auth",
	"avro",
	"aws",
	"azureml",
	"azureopenai",
	"backoff",
	"base64",
	"bedrock",
	"biglake",
	"bool",
	"byok",
	"byos",
	"ccpm",
	"cel",
	"cfu",
	"cidr",
	"cku",
	"cli",
	"clojure",
	"cmf",
	"codec",
	"config",
	"configs",
	"configurationcontrol",
	"confluent_jdbc",
	"consumer.config",
	"cosmosdb",
	"couchbase",
	"cpp",
	"crl",
	"crn",
	"csharp",
	"csu",
	"datetime",
	"decrypt",
	"dek",
	"deregister",
	"deserializer",
	"deserializers",
	"detached-savepoint",
	"dns",
	"ecku",
	"eg",
	"elastic",
	"env",
	"eu",
	"failover",
	"filepath",
	"fireworksai",
	"flink",
	"formatter",
	"gcm",
	"gcp",
	"geo",
	"googleai",
	"gzip",
	"hostname",
	"html",
	"http",
	"https",
	"iam",
	"integrations",
	"io",
	"ip",
	"ips",
	"jdbc",
	"jit",
	"json",
	"jsonschema",
	"jwks",
	"JWT",
	"enum",
	"kafka",
	"kek",
	"keychain",
	"kms",
	"kotlin",
	"kraft",
	"ksql",
	"ksqldb",
	"ktor",
	"kubernetes",
	"librdkafka",
	"lifecycle",
	"lkc",
	"lsrc",
	"lz4",
	"mcp",
	"mcp_server",
	"md",
	"mds",
	"mins",
	"mongodb",
	"name1",
	"name2",
	"namespace",
	"nodejs",
	"oauth",
	"openai",
	"pem",
	"pinecone",
	"plaintext",
	"prem",
	"privatelink",
	"producer.config",
	"prometheus",
	"protobuf",
	"psc",
	"rbac",
	"rc",
	"readonly",
	"readwrite",
	"recv",
	"rescale",
	"rest",
	"restapi",
	"rfc3339",
	"rtce",
	"rtcetopic",
	"ruleset",
	"s3",
	"s3vectors",
	"sa",
	"sagemaker",
	"sasl",
	"savepoint",
	"savepoints",
	"scala",
	"schemas",
	"scim",
	"semver",
	"server",
	"signup",
	"siv",
	"springboot",
	"sql",
	"sse",
	"ssl",
	"sso",
	"stdin",
	"streamable",
	"streamable_http",
	"subresource",
	"systest",
	"tableflow",
	"tcp",
	"transactional",
	"transitgateway",
	"transport_type",
	"txt",
	"ui",
	"undelete",
	"undeleted",
	"unregister",
	"uri",
	"url",
	"us",
	"usd",
	"usm",
	"v2",
	"vertexai",
	"vnet",
	"vpc",
	"vv",
	"vvv",
	"vvvv",
	"webhook",
	"whitelist",
	"wikipedia",
	"workspace",
	"yaml",
	"yml",
	"zstd",
	// cli-tfgen:lint-vocabWords — DO NOT REMOVE (verified by TestCliTfgenMarkers)
}

var (
	affFile string
	dicFile string
	debug   bool
)

func init() {
	flag.StringVar(&affFile, "aff-file", "", "hunspell .aff file")
	flag.StringVar(&dicFile, "dic-file", "", "hunspell .dic file")
	flag.BoolVar(&debug, "debug", false, "print debug output")
}

func main() {
	// Set up test server for feature flags called by the code
	testBackend := testserver.StartTestCloudServer(&testing.T{}, true)
	defer testBackend.Close()

	flag.Parse()

	vocab, err := gospell.NewGoSpell(affFile, dicFile)
	if err != nil {
		panic(err)
	}
	for _, word := range vocabWords {
		vocab.AddWordRaw(strings.ToLower(word))
		vocab.AddWordRaw(strings.ToUpper(word))
	}
	linter.SetVocab(vocab)

	l := linter.Linter{
		Rules:     commandRules,
		FlagRules: flagRules,
		Debug:     debug,
	}

	// Lint all three subsets of commands: no context, cloud, and on-prem
	configs := []*config.Config{
		{CurrentContext: "No Context"},
		{CurrentContext: "Cloud", Contexts: map[string]*config.Context{"Cloud": {PlatformName: "https://confluent.cloud"}}},
		{CurrentContext: "On-Prem", Contexts: map[string]*config.Context{"On-Prem": {PlatformName: "https://example.com"}}},
	}

	code := 0
	for _, cfg := range configs {
		cfg.IsTest = true
		cfg.Version = new(pversion.Version)

		cmd := internal.NewConfluentCommand(cfg)
		if err := l.Lint(cmd); err != nil {
			fmt.Printf(`For context "%s", %v`, cfg.CurrentContext, err)
			code = 1
		}
	}
	os.Exit(code)
}
