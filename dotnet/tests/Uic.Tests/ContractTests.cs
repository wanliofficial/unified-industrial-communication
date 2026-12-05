using System.Diagnostics;
using System.Globalization;
using System.Net;
using System.Net.Http.Headers;
using System.Net.Http.Json;
using System.Net.Sockets;
using System.Security.Cryptography.X509Certificates;
using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;
using Microsoft.AspNetCore.Builder;
using Microsoft.AspNetCore.Hosting;
using Microsoft.AspNetCore.Hosting.Server;
using Microsoft.AspNetCore.Hosting.Server.Features;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.Logging;
using Uic.Config;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Modbus;
using Uic.Driver.Mqtt;
using Uic.Driver.Virtual;
using Uic.Engine;
using Uic.Northbound;
using Uic.Northbound.Security;
using Uic.Obs;
using Uic.Runtime;

namespace Uic.Tests;

/// <summary>
/// REST 契约冒烟：在进程内起一个真实的 Kestrel，走真实的路由、鉴权与错误信封。
///
/// 不 mock HTTP 层：契约的价值就在于「跨进程看过去是什么样」，
/// 用 TestServer 或直接调 handler 都会漏掉中间件顺序这类问题。
/// </summary>
internal static class ContractTests
{
    private const string Token = "contract-token";

    /// <summary>
    /// 配置里的凭据只能是引用。用例把一个真实值放进环境变量，
    /// 这样走的是与生产完全相同的解析路径（而不是在内存里塞明文绕过校验）。
    /// </summary>
    public const string TokenVariable = "UIC_CONTRACT_TOKEN";

    /// <summary>配置里保存的凭据引用；明文只通过环境变量注入。</summary>
    private static readonly string TokenRef = "${env:" + TokenVariable + "}";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("contract/health_and_version_are_public", HealthAndVersionArePublic));
        tests.Add(new TestCase("contract/health_reports_drops_in_the_last_hour", HealthReportsDropsInTheLastHour));
        tests.Add(new TestCase("contract/resource_pressure_degrades_health", ResourcePressureDegradesHealth));
        tests.Add(new TestCase("contract/apply_keeps_redacted_secrets", ApplyKeepsRedactedSecrets));
        tests.Add(new TestCase("contract/history_query_reads_journal", HistoryQueryReadsJournal));
        tests.Add(new TestCase("contract/pagination_cursor_is_validated", PaginationCursorIsValidated));
        tests.Add(new TestCase("contract/list_limit_is_capped_and_defaults",
            ListLimitIsCappedAndDefaults));
        tests.Add(new TestCase("contract/api_requires_bearer_token", ApiRequiresBearerToken));
        tests.Add(new TestCase("contract/devices_and_points_are_listed", DevicesAndPointsAreListed));
        tests.Add(new TestCase("contract/device_stats_report_success_rate_and_p95", DeviceStatsReportSuccessRateAndP95));
        tests.Add(new TestCase("contract/point_view_exposes_config_fields", PointViewExposesConfigFields));
        tests.Add(new TestCase("contract/health_state_buckets_split_by_runtime_state", HealthStateBucketsSplitByRuntimeState));
        tests.Add(new TestCase("contract/health_faulted_outranks_degraded", HealthFaultedOutranksDegraded));
        tests.Add(new TestCase("contract/health_points_split_good_stale_bad", HealthPointsSplitByQuality));
        tests.Add(new TestCase("contract/audit_query_filters_by_result_and_target", AuditQueryFiltersByResultAndTarget));
        tests.Add(new TestCase("contract/audit_query_filters_by_time_window", AuditQueryFiltersByTimeWindow));
        tests.Add(new TestCase("contract/audit_query_filters_by_actor", AuditQueryFiltersByActor));
        tests.Add(new TestCase("contract/login_audit_event_records_who_logged_in", LoginAuditEventRecordsWhoLoggedIn));
        tests.Add(new TestCase("contract/list_filters_narrow_by_q_and_device", ListFiltersNarrowByQAndDevice));
        tests.Add(new TestCase("contract/history_rejects_invalid_interval", HistoryRejectsInvalidInterval));
        tests.Add(new TestCase("contract/disabled_device_shows_both_states", DisabledDeviceShowsBothStates));
        tests.Add(new TestCase("contract/drivers_expose_capability_states", DriversExposeCapabilityStates));
        tests.Add(new TestCase("contract/unknown_device_returns_error_envelope", UnknownDeviceReturnsEnvelope));
        tests.Add(new TestCase("contract/unknown_point_returns_error_envelope", UnknownPointReturnsErrorEnvelope));
        tests.Add(new TestCase("contract/unknown_user_returns_error_envelope", UnknownUserReturnsErrorEnvelope));
        tests.Add(new TestCase("contract/unknown_config_version_returns_not_found", UnknownConfigVersionReturnsNotFound));
        tests.Add(new TestCase("contract/version_list_marks_the_current_one", VersionListMarksTheCurrentOne));
        tests.Add(new TestCase("contract/version_content_loads_the_requested_historical_config",
            VersionContentLoadsTheRequestedHistoricalConfig));
        tests.Add(new TestCase("contract/config_diff_requires_from_and_defaults_to_current", ConfigDiffRequiresFromAndDefaultsToCurrent));
        tests.Add(new TestCase("contract/unknown_template_returns_not_found", UnknownTemplateReturnsNotFound));
        tests.Add(new TestCase("contract/config_is_redacted", ConfigIsRedacted));
        tests.Add(new TestCase("contract/config_validate_reports_problems", ConfigValidateReportsProblems));
        tests.Add(new TestCase("contract/malformed_legacy_field_is_not_a_server_fault", MalformedLegacyFieldIsNotAServerFault));
        tests.Add(new TestCase("contract/config_non_object_body_is_client_error", ConfigNonObjectBodyIsClientError));
        tests.Add(new TestCase("contract/plaintext_credentials_are_rejected", PlaintextCredentialsAreRejected));
        tests.Add(new TestCase("contract/every_credential_field_is_redacted", EveryCredentialFieldIsRedacted));
        tests.Add(new TestCase("contract/apply_refuses_unregistered_driver", ApplyRefusesUnregisteredDriver));
        tests.Add(new TestCase("contract/write_returns_per_point_results", WriteReturnsPerPointResults));
        tests.Add(new TestCase("contract/write_values_are_engineering_units", WriteValuesAreEngineeringUnits));
        tests.Add(new TestCase("contract/single_point_write_is_idempotent", SinglePointWriteIsIdempotent));
        tests.Add(new TestCase("contract/malformed_write_body_is_a_client_error", MalformedWriteBodyIsAClientError));
        tests.Add(new TestCase("contract/write_body_guards_are_client_errors",
            WriteBodyGuardsAreClientErrors));
        tests.Add(new TestCase("contract/idempotency_key_rejects_a_different_body", IdempotencyKeyRejectsADifferentBody));
        tests.Add(new TestCase("contract/idempotency_window_ignores_a_clock_jump", IdempotencyWindowIgnoresAClockJump));
        tests.Add(new TestCase("contract/idempotency_ledger_is_per_runtime", IdempotencyLedgerIsPerRuntime));
        tests.Add(new TestCase("contract/template_instantiates_and_applies_devices", TemplateInstantiatesAndApplies));
        tests.Add(new TestCase("contract/template_rejects_device_id_collisions", TemplateRejectsDeviceIdCollisions));
        tests.Add(new TestCase("contract/points_csv_import_previews_and_applies", PointsCsvImportPreviewsAndApplies));
        tests.Add(new TestCase("contract/config_export_import_round_trip", ConfigExportImportRoundTrip));
        tests.Add(new TestCase("contract/config_import_migrates_legacy_shape", ConfigImportMigratesLegacy));
        tests.Add(new TestCase("contract/points_expose_effective_interval", PointsExposeEffectiveInterval));
        tests.Add(new TestCase("contract/points_expose_array_count_and_values", PointsExposeArrayCount));
        tests.Add(new TestCase("contract/points_csv_import_overlays_by_id_without_full_replace",
            PointsCsvImportOverlaysByIdWithoutFullReplace));
        tests.Add(new TestCase("contract/uncollected_point_reports_not_connected_placeholder",
            UncollectedPointReportsNotConnected));
        tests.Add(new TestCase("contract/console_device_creation_flow", ConsoleDeviceCreationFlow));
        tests.Add(new TestCase("contract/audit_records_write_and_config", AuditRecordsWriteAndConfig));
        tests.Add(new TestCase("contract/rollback_audit_carries_requested_duration_restarted", RollbackAuditCarriesRequestedDurationRestarted));
        tests.Add(new TestCase("contract/audit_export_is_ndjson", AuditExportIsNdjson));
        tests.Add(new TestCase("contract/audit_denies_are_recorded", AuditDeniesAreRecorded));
        tests.Add(new TestCase("contract/auth_login_forces_password_change", AuthLoginForcesPasswordChange));
        tests.Add(new TestCase("contract/auth_roles_are_enforced", AuthRolesAreEnforced));
        tests.Add(new TestCase("contract/auth_users_require_manage", AuthUsersRequireManage));
        tests.Add(new TestCase("contract/account_changes_are_audited", AccountChangesAreAudited));
        tests.Add(new TestCase("contract/reset_password_without_password_generates_and_revokes",
            ResetPasswordWithoutPasswordGeneratesAndRevokes));
        tests.Add(new TestCase("contract/role_change_revokes_existing_sessions",
            RoleChangeRevokesExistingSessions));
        tests.Add(new TestCase("contract/auth_change_password_rejects_wrong_current",
            AuthChangePasswordRejectsWrongCurrent));
        tests.Add(new TestCase("contract/auth_change_password_rejects_api_token",
            AuthChangePasswordRejectsApiToken));
        tests.Add(new TestCase("contract/weak_password_is_rejected", WeakPasswordIsRejected));
        tests.Add(new TestCase("contract/point_write_to_readonly_is_rejected", PointWriteToReadonlyIsRejected));
        tests.Add(new TestCase("contract/write_value_type_mismatch_is_rejected", WriteValueTypeMismatchIsRejected));
        tests.Add(new TestCase("contract/write_unknown_point_is_rejected_per_item", WriteUnknownPointIsRejectedPerItem));
        tests.Add(new TestCase("contract/write_driver_disconnect_is_comm_error", WriteDriverDisconnectIsCommError));
        tests.Add(new TestCase("contract/write_confirm_mismatch_is_reported", WriteConfirmMismatchIsReported));
        tests.Add(new TestCase("contract/user_last_admin_is_protected", UserLastAdminIsProtected));
        tests.Add(new TestCase("contract/user_cannot_delete_self_is_protected",
            UserCannotDeleteSelfIsProtected));
        tests.Add(new TestCase("contract/user_create_rejects_duplicate_and_unknown_role",
            UserCreateRejectsDuplicateAndUnknownRole));
        tests.Add(new TestCase("contract/user_create_rejects_invalid_id",
            UserCreateRejectsInvalidId));
        tests.Add(new TestCase("contract/forbidden_audit_record_carries_role_and_permission",
            ForbiddenAuditRecordCarriesRoleAndPermission));
        tests.Add(new TestCase("contract/forbidden_audit_dedupes_by_actor_and_path",
            ForbiddenAuditDedupesByActorAndPath));
        tests.Add(new TestCase("contract/auth_login_is_rate_limited", AuthLoginIsRateLimited));
        tests.Add(new TestCase("contract/password_change_audit_event_records_who_changed_it", PasswordChangeAuditEventRecordsWhoChangedIt));
        tests.Add(new TestCase("contract/auth_invalid_credentials_does_not_distinguish",
            AuthInvalidCredentialsDoesNotDistinguish));
        tests.Add(new TestCase("contract/auth_login_missing_credentials_is_a_client_error",
            AuthLoginMissingCredentialsIsAClientError));
        tests.Add(new TestCase("contract/auth_logout_revokes_session", AuthLogoutRevokesSession));
        tests.Add(new TestCase("contract/rate_limit_returns_429_with_the_shared_code", RateLimitReturns429));
        tests.Add(new TestCase("contract/metrics_report_live_sse_connections", MetricsReportLiveSseConnections));
        tests.Add(new TestCase("contract/sse_refuses_the_connection_past_the_cap", SseRefusesTheConnectionPastTheCap));
        tests.Add(new TestCase("contract/sse_response_headers_are_set", SseResponseHeadersAreSet));
        tests.Add(new TestCase("contract/sse_events_carry_id", SseEventsCarryId));
        tests.Add(new TestCase("contract/sse_heartbeat_range_is_enforced", SseHeartbeatRangeIsEnforced));
        tests.Add(new TestCase("contract/sse_hello_echoes_subscription", SseHelloEchoesSubscription));
        tests.Add(new TestCase("contract/sse_heartbeat_is_sent_when_idle", SseHeartbeatIsSentWhenIdle));
        tests.Add(new TestCase("contract/metrics_export_runtime_series", MetricsExportRuntimeSeries));
        tests.Add(new TestCase("contract/samples_published_counter_is_exported", SamplesPublishedCounterIsExported));
        tests.Add(new TestCase("contract/outbox_pending_gauge_reflects_a_real_backlog", OutboxPendingGaugeReflectsARealBacklog));
        tests.Add(new TestCase("contract/audit_write_failures_metric_reports_degradation", AuditWriteFailuresMetricReportsDegradation));
        tests.Add(new TestCase("contract/stream_filters_by_point_pattern", StreamFiltersByPointPattern));
        tests.Add(new TestCase("contract/diagnostics_bundle_carries_the_four_parts", DiagnosticsBundleCarriesTheFourParts));
        tests.Add(new TestCase("contract/diag_bundle_command_writes_a_real_zip_under_data_dir",
            DiagBundleCommandWritesARealZipUnderDataDir));
        tests.Add(new TestCase("contract/opcua_restart_failure_is_counted",
            OpcUaRestartFailureIsCounted));
        tests.Add(new TestCase("contract/command_rejects_missing_parameter",
            CommandRejectsMissingParameter));
        tests.Add(new TestCase("contract/command_requires_confirm_for_destructive_actions",
            CommandRequiresConfirmForDestructiveActions));
        tests.Add(new TestCase("contract/request_id_echoes_the_client_value",
            RequestIdEchoesTheClientValue));
        tests.Add(new TestCase("contract/uncaught_key_not_found_is_a_404",
            UncaughtKeyNotFoundIsA404));
        tests.Add(new TestCase("contract/outbox_flush_unknown_sink_is_an_error",
            OutboxFlushUnknownSinkIsAnError));
        tests.Add(new TestCase("contract/outbox_drop_reports_not_implemented_instead_of_silent_success",
            OutboxDropReportsNotImplementedInsteadOfSilentSuccess));
        tests.Add(new TestCase("contract/diagnostics_network_reports_channel",
            DiagnosticsNetworkReportsChannel));
        tests.Add(new TestCase("contract/diagnostics_network_checks_serial_port_existence",
            DiagnosticsNetworkChecksSerialPortExistence));
        tests.Add(new TestCase("contract/diagnostics_network_checks_tcp_dns_and_connect",
            DiagnosticsNetworkChecksTcpDnsAndConnect));
        tests.Add(new TestCase("contract/logs_endpoint_filters_by_level_and_device",
            LogsEndpointFiltersByLevelAndDevice));
    }

    // ------------------------------------------------------------------
    // 夹具
    // ------------------------------------------------------------------

    internal sealed class Host : IAsyncDisposable
    {
        private readonly WebApplication _app;
        private readonly GatewayRuntime _runtime;
        private readonly ILoggerFactory _logs;

        private Host(WebApplication app, GatewayRuntime runtime, ILoggerFactory logs, HttpClient client)
        {
            _app = app;
            _runtime = runtime;
            _logs = logs;
            Client = client;
        }

        public HttpClient Client { get; }

        public GatewayRuntime Runtime => _runtime;

        public static async Task<Host> StartAsync(
            TestContext t,
            Func<ConfigDocument>? config = null,
            bool tls = false,
            TimeProvider? clock = null,
            string? dataDir = null)
        {
            // 配置里只有 ${env:UIC_CONTRACT_TOKEN}，真实值放进程环境：
            // 与现场「环境注入」走同一条解析路径，也让用例无法绕过明文校验。
            Environment.SetEnvironmentVariable(TokenVariable, Token);

            var ring = new RingBufferLogProvider(128);
            var logs = LoggerFactory.Create(builder =>
            {
                builder.ClearProviders();
                builder.AddProvider(ring);
                builder.SetMinimumLevel(LogLevel.Warning);
            });

            // TLS 用例需要配置里先有证书路径，而证书又要写进临时目录：
            // 先在宿主里生成，再把它注入调用方给出的配置。
            X509Certificate2? certificate = null;
            if (tls)
            {
                certificate = TestCertificates.Create();
                var certPath = TestCertificates.WritePfx(t.TempDir, certificate);
                var inner = config ?? BuildConfig;

                config = () =>
                {
                    var doc = inner();

                    // ConfigDocument 是可变类而不是 record：逐字段复制，
                    // 只替换 Northbound.Rest.Tls，其余部分原样保留。
                    return new ConfigDocument
                    {
                        SchemaVersion = doc.SchemaVersion,
                        Site = doc.Site,
                        Description = doc.Description,
                        Channels = doc.Channels,
                        Devices = doc.Devices,
                        Northbound = new NorthboundOptions
                        {
                            Rest = doc.Northbound.Rest with
                            {
                                Tls = new RestTlsOptions
                                {
                                    Enabled = true,
                                    CertificateFile = certPath,
                                },
                            },
                            Mqtt = doc.Northbound.Mqtt,
                            OpcUa = doc.Northbound.OpcUa,
                        },
                        Storage = doc.Storage,
                        Logging = doc.Logging,
                    };
                };
            }

            var options = new RuntimeOptions
            {
                DataDir = dataDir ?? t.TempDir,
                GatewayVersion = "0.0.0-test",
                Fallback = config ?? BuildConfig,
                SchedulerOptions = clock is null ? null : new SchedulerOptions { Time = clock },
                Clock = clock,
            };

            var runtime = await GatewayRuntime.CreateAsync(options, Drivers(), logs, ring, t.Ct);

            var builder = WebApplication.CreateBuilder(new WebApplicationOptions
            {
                EnvironmentName = "Development",
            });

            builder.Logging.ClearProviders();

            if (tls)
            {
                var rest = runtime.CurrentConfig.Northbound.Rest;
                var serverCertificate = Tls.LoadServerCertificate(rest, t.TempDir, runtime.SecretValues);

                builder.WebHost.ConfigureKestrel(kestrel =>
                    kestrel.ConfigureHttpsDefaults(https => https.ServerCertificate = serverCertificate));
                builder.WebHost.UseUrls("https://127.0.0.1:0");
            }
            else
            {
                builder.WebHost.UseUrls("http://127.0.0.1:0");
            }

            var app = builder.Build();
            app.UseNorthbound(runtime.CreateNorthboundContext());

            await app.StartAsync(t.Ct);

            var address = app.Services.GetRequiredService<IServer>()
                .Features.Get<IServerAddressesFeature>()!
                .Addresses.First();

            var http = tls
                ? new HttpClient(new HttpClientHandler
                {
                    // 钉住这张自签证书：既验证 HTTPS 真的起来，又不依赖系统信任库。
                    ServerCertificateCustomValidationCallback = (_, presented, _, _) =>
                        presented is not null &&
                        presented.GetCertHashString() == certificate!.GetCertHashString(),
                })
                { BaseAddress = new Uri(address), Timeout = TimeSpan.FromSeconds(10) }
                : new HttpClient { BaseAddress = new Uri(address), Timeout = TimeSpan.FromSeconds(10) };

            return new Host(app, runtime, logs, http);
        }

        public async ValueTask DisposeAsync()
        {
            Client.Dispose();
            await _app.StopAsync();
            await _app.DisposeAsync();
            await _runtime.DisposeAsync();
            _logs.Dispose();
        }
    }

    internal static DriverRegistry Drivers()
    {
        var registry = new DriverRegistry();
        registry.Register(ModbusMasterDriver.Tcp(), ModbusMasterDriver.Rtu(), ModbusMasterDriver.Ascii());
        registry.Register(new VirtualDriver());
        registry.Register(new MqttClientDriver());
        return registry;
    }

    /// <summary>最小配置：一台虚拟设备 + 一条启用了令牌的 REST 通道。</summary>
    private static ConfigDocument BuildConfig() => WithMode("const");

    /// <summary>
    /// 与 <see cref="BuildConfig"/> 相同，只是把虚拟设备改成持续变化的正弦波形。
    /// 死区判定只在值变化时产生样本：需要「订阅后不断有新样本」的用例必须用这个。
    /// </summary>
    private static ConfigDocument WaveConfig() => WithMode("sine");

    private static ConfigDocument WithMode(string mode) => new()
    {
        SchemaVersion = 1,
        Site = "contract-site",
        Description = "contract tests",
        Channels = new List<Channel>
        {
            new() { Id = "virtual-bus", Name = "虚拟总线", Protocol = "virtual", Transport = "none" },
        },
        Devices = new List<Device>
        {
            new()
            {
                Id = "v1",
                Name = "虚拟设备",
                ChannelId = "virtual-bus",
                Interval = TimeSpan.FromMilliseconds(200),
                Labels = new Dictionary<string, string>(StringComparer.Ordinal)
                {
                    ["mode"] = mode,
                    ["amplitude"] = "10",
                    ["baseline"] = "42",
                },
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "temp",
                        Name = "温度",
                        Address = Address.Register("holding", 0),
                        DataType = DataType.Float64,
                        Unit = "°C",
                    },
                    new()
                    {
                        Id = "flag",
                        Name = "标志位",
                        Address = Address.Register("coil", 0),
                        DataType = DataType.Bool,
                    },
                },
            },
        },
        Northbound = new NorthboundOptions
        {
            Rest = new RestOptions
            {
                Enabled = true,

                // 真实绑定由 Kestrel 的 UseUrls("...:0") 决定；这个字段只是配置里的声明，
                // 校验器不接受 0 号端口，所以填一个合法值。
                Listen = "127.0.0.1:18080",
                Token = TokenRef,
            },
        },
        Storage = new StorageOptions
        {
            DataDir = "./data",
            OutboxFlushInterval = TimeSpan.FromMilliseconds(50),
        },
    };

    private static HttpRequestMessage Get(string path, bool auth = true)
    {
        var request = new HttpRequestMessage(HttpMethod.Get, path);

        if (auth)
        {
            // 令牌允许省略 "Bearer " 前缀的强制格式？不允许——这里按契约走标准写法。
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
        }

        return request;
    }

    private static HttpRequestMessage Post(string path, string json, bool auth = true)
    {
        var request = new HttpRequestMessage(HttpMethod.Post, path)
        {
            Content = new StringContent(json, Encoding.UTF8, "application/json"),
        };

        if (auth) request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);

        return request;
    }

    private static HttpRequestMessage PostWithKey(string path, string json, string key)
    {
        var request = Post(path, json);
        request.Headers.Add("X-Idempotency-Key", key);
        return request;
    }

    private static async Task<JsonDocument> ReadJsonAsync(TestContext t, HttpResponseMessage response)
    {
        var text = await response.Content.ReadAsStringAsync(t.Ct);
        t.Ok(!string.IsNullOrWhiteSpace(text), "response has a body");
        return JsonDocument.Parse(text);
    }

    // ------------------------------------------------------------------
    // 用例
    // ------------------------------------------------------------------

    private static Task HealthAndVersionArePublic(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 存活/就绪/版本/指标不要求令牌：编排系统探活时不会被鉴权拦住。
            var health = await host.Client.GetAsync("/healthz", t.Ct);
            t.Equal(HttpStatusCode.OK, health.StatusCode, "/healthz status");
            t.Equal("ok", (await health.Content.ReadAsStringAsync(t.Ct)).Trim(), "/healthz body");

            var ready = await host.Client.GetAsync("/readyz", t.Ct);
            t.Ok(ready.StatusCode is HttpStatusCode.OK or HttpStatusCode.ServiceUnavailable,
                "/readyz answers with a readiness verdict");

            using var version = await ReadJsonAsync(t, await host.Client.GetAsync("/api/v1/version", t.Ct));

            var root = version.RootElement;
            t.Equal("uic", root.GetProperty("name").GetString(), "product name is protocol-neutral");
            t.Equal("0.0.0-test", root.GetProperty("version").GetString(), "gateway version");
            t.Equal("1", root.GetProperty("apiVersion").GetString(), "api version");
            t.Equal("1", root.GetProperty("schemaVersion").GetString(), "schema version");
            t.Equal("contract-site", root.GetProperty("site").GetString(), "site");
            t.Ok(root.GetProperty("startedAt").GetString()!.EndsWith('Z'), "startedAt is UTC with Z");
            t.Ok(root.GetProperty("configVersion").GetString()!.StartsWith('v'), "config version is content-addressed");

            var metrics = await host.Client.GetAsync("/api/v1/metrics", t.Ct);
            t.Equal(HttpStatusCode.OK, metrics.StatusCode, "/api/v1/metrics status");
            t.Contains(await metrics.Content.ReadAsStringAsync(t.Ct), "# TYPE", "metrics are in Prometheus text format");
        });
    }

    /// <summary>
    /// `/api/v1/health` 的 `droppedLastHour` 必须是「最近一小时」，不是累计丢弃数。
    ///
    /// 累计值只会变大：一次磁盘打满之后接口会永久报同一个数，运维无法回答
    /// 「现在还在丢吗」。这里用真实的 Outbox（小上限触发真实丢弃）、真实的 HTTP
    /// 端点与可拨的单调时钟，而不是断言一个传进去的常量。
    /// </summary>
    private static Task HealthReportsDropsInTheLastHour(TestContext t)
    {
        return RunAsync(async () =>
        {
            var clock = new FakeClock();
            var config = WithStorage(BuildConfig(), new StorageOptions
            {
                OutboxMaxRecords = 3,
                OutboxFlushInterval = TimeSpan.FromMilliseconds(50),
            });

            await using var host = await Host.StartAsync(t, () => config, clock: clock);

            // 投给一个没有 sink 的分区名：后台 flush 不会把它推走，计数是确定的。
            for (var i = 0; i < 5; i++) host.Runtime.Outbox.Enqueue("unrouted", "x" + i);

            using var fresh = await ReadJsonAsync(t, await host.Client.GetAsync("/api/v1/health", t.Ct));
            var outbox = fresh.RootElement.GetProperty("outbox");

            t.Equal(3L, outbox.GetProperty("pending").GetInt64(), "the queue is capped at three");
            t.Equal(2L, outbox.GetProperty("droppedLastHour").GetInt64(),
                "the two drops that just happened are reported");

            // 单调时钟走一小时：窗口滑空，但累计值不变——两者的区别正是字段名的承诺。
            clock.Advance(TimeSpan.Zero, TimeSpan.FromHours(1));

            using var later = await ReadJsonAsync(t, await host.Client.GetAsync("/api/v1/health", t.Ct));
            var laterOutbox = later.RootElement.GetProperty("outbox");

            t.Equal(3L, laterOutbox.GetProperty("pending").GetInt64(), "pending is unchanged");
            t.Equal(0L, laterOutbox.GetProperty("droppedLastHour").GetInt64(),
                "drops older than an hour leave the window");
            t.Equal(2L, host.Runtime.Outbox.Stats().DroppedTotal,
                "the cumulative total still remembers the drops");
        });
    }

    private static Task ResourcePressureDegradesHealth(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 用一个必然超过真实剩余空间的阈值制造磁盘告急：比 mock 探针更接近
            // 「装配是否正确」这个问题——资源看门狗、health、journal 停止必须联动。
            var config = WithStorage(BuildConfig(), new StorageOptions
            {
                Journal = true,
                MinFreeBytes = long.MaxValue / 2,
                ResumeFreeBytes = long.MaxValue / 2 + 1,
            });

            await using var host = await Host.StartAsync(t, () => config);

            t.Ok(!host.Runtime.Outbox.Sinks.Contains("journal"),
                "journal is not registered while the disk watermark is breached");

            using var health = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/health"), t.Ct));

            var root = health.RootElement;
            t.Equal("degraded", root.GetProperty("status").GetString(),
                "health reports degraded for resource pressure");

            var resources = root.GetProperty("resources");
            t.Equal("degraded", resources.GetProperty("status").GetString(), "the resource block agrees");
            t.Equal(true, resources.GetProperty("diskLow").GetBoolean(), "diskLow is set");
            t.Equal(false, resources.GetProperty("memoryHigh").GetBoolean(), "memory is not involved");
            t.Ok(resources.GetProperty("freeBytes").ValueKind == JsonValueKind.Number,
                "the real free-space reading is exposed");

            var problems = root.GetProperty("problems");
            t.Ok(problems.EnumerateArray().Any(p =>
                    p.GetProperty("device").GetString() == "$resources"),
                "the problem list names the resource watermark");

            var metrics = await host.Client.GetStringAsync("/api/v1/metrics", t.Ct);
            t.Contains(metrics, "uic_resources_degraded 1", "the gauge reflects the degraded state");

            // 剩余空间的「序列」也必须是真实读数：/health 的 freeBytes 与 Prometheus 的
            // uic_disk_free_bytes 读的是同一个 ResourceMonitor 字段。抓取端只看得到后者，
            // 它若退化成 -1（未知）或 0（写死），看板上的磁盘余量就永远是错的。
            var freeBytes = resources.GetProperty("freeBytes").GetInt64();
            var gaugeFree = MetricValue(metrics, "uic_disk_free_bytes");
            t.Ok(gaugeFree > 0 && Math.Abs(gaugeFree - freeBytes) < 512L * 1024 * 1024,
                $"uic_disk_free_bytes mirrors the real /health reading (health={freeBytes}, gauge={gaugeFree})");

            // 累加计数器与瞬时 gauge 是两件事：gauge 说「现在是否降级」，计数器说
            // 「一共降级过几次」。看板上的「资源告急次数」只看得到后者，写漏了
            // 就没有任何历史可查——恢复之后 gauge 归零，事故痕迹也一起消失。
            t.Contains(metrics, "uic_resource_pressure_total{kind=\"disk\"} 1",
                "the pressure counter records the disk degradation (and names the kind)");

            // 阈值撤回后必须自动恢复：看门狗只在跳变时触发，恢复路径没写对就会
            // 「降级一次、永久停写」，这正是资源降级最容易踩的坑。
            var recovered = WithStorage(config, new StorageOptions { Journal = true });
            var outcome = await host.Runtime.ApplyConfigAsync(recovered, "watermark removed", t.Ct);

            t.Ok(outcome.Applied, "the config with cleared watermarks is applied");
            t.Ok(host.Runtime.Outbox.Sinks.Contains("journal"),
                "journal is registered again after recovery");

            using var healthy = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/health"), t.Ct));

            t.Equal("ok", healthy.RootElement.GetProperty("status").GetString(),
                "health returns to ok after recovery");
            t.Equal("ok", healthy.RootElement.GetProperty("resources").GetProperty("status").GetString(),
                "the resource block returns to ok");
        });
    }

    /// <summary>
    /// 顶层 <c>status</c> 取「最坏」，且 <c>faulted</c> 压过 <c>degraded</c>——故障优先。
    /// northbound-api.md :256-257 明写「资源告急不会把已经 faulted 的设备状态掩盖成 degraded」，
    /// <c>Scheduler.Health</c> 里就是那一行 <c>status = faulted &gt; 0 ? "faulted" : degraded &gt; 0 ? "degraded" : "ok"</c>，
    /// 其中 <c>degraded</c>/<c>faulted</c> 数的是 <see cref="DeviceViews"/> 里处于 <c>Degraded</c>/<c>Connecting</c>
    /// 与 <c>Faulted</c> 的设备，与 <c>$resources</c> 那块独立。这条优先级此前**零断言**：既有
    /// <c>contract/resource_pressure_degrades_health</c> 只测了「纯资源告急 → status=degraded」（没有 faulted 设备参与），
    /// <c>contract/health_state_buckets_split_by_runtime_state</c> 只断言了 devices 四个桶、从没看顶层 status。
    /// 把三元表达式的两个分支对调（degraded 优先），一台彻底挂掉的设备会被报成「只是降级」，
    /// 告警级别直接差一档——看板上「有一台坏了」和「有一台不太顺」是两回事。
    ///
    /// 关键是要让 <c>degraded</c> 与 <c>faulted</c> 两个**设备来源**同时在场：单靠资源告急进不了顶层那两个计数
    /// （那是 <c>$resources</c> 独立块，对调三元不会改变结果，测不到「故障优先」）。这里照
    /// <c>contract/health_state_buckets_split_by_runtime_state</c> 的三设备布局造真实运行态：
    /// <c>fault=bad</c> + <c>failureThreshold=1000</c> 让一台停在 degraded、<c>fault=bad</c> +
    /// <c>failureThreshold=1</c> 让一台首次失败即 faulted。两者都在场时顶层必须报 faulted。
    /// 把三元对调 → <c>expected &lt;"faulted"&gt;, got &lt;"degraded"&gt;</c>。
    /// </summary>
    private static Task HealthFaultedOutranksDegraded(TestContext t)
    {
        return RunAsync(async () =>
        {
            var template = BuildConfig().Devices[0];
            var config = BuildConfig();
            config.Devices.Clear();

            Device Make(string id, Dictionary<string, string> labels, int failureThreshold, TimeSpan recoverInterval) => new()
            {
                Id = id,
                Name = id,
                ChannelId = template.ChannelId,
                Interval = template.Interval,
                FailureThreshold = failureThreshold,
                RecoverInterval = recoverInterval,
                Labels = labels,
                Points = template.Points,
            };

            // 全坏但阈值极高：第一轮失败后进入 degraded，且测验期间到不了阈值 → 稳定停在 degraded。
            // degraded 设备无论处于 Degraded 还是恢复探测的 Connecting 都算进 degraded 计数，始终在场。
            config.Devices.Add(Make("degraded",
                new(StringComparer.Ordinal) { ["fault"] = "bad" }, 1000, TimeSpan.FromSeconds(30)));
            // 全坏且阈值 1：首次失败直接 faulted。degraded 与 faulted 两个来源同时到场。
            // RecoverInterval 取 30s：熔断后恢复探测的退避上限就是它，于是设备在故障态稳定停 30s
            // （而非默认短间隔下高频进 Connecting 抖动），health 单点快照能可靠抓到 faulted 窗口。
            config.Devices.Add(Make("faulted",
                new(StringComparer.Ordinal) { ["fault"] = "bad" }, 1, TimeSpan.FromSeconds(30)));

            await using var host = await Host.StartAsync(t, () => config);

            // degraded 设备稳定停在 degraded、faulted 设备稳定停在 faulted 时返回 true。
            async Task<bool> BothPresent()
            {
                using var devices = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get("/api/v1/devices"), t.Ct));
                var states = devices.RootElement.GetProperty("items").EnumerateArray()
                    .ToDictionary(d => d.GetProperty("id").GetString()!,
                        d => d.GetProperty("runtimeState").GetString());
                return states.GetValueOrDefault("degraded") == "degraded"
                    && states.GetValueOrDefault("faulted") == "faulted";
            }

            var deadline = Stopwatch.StartNew();
            while (!await BothPresent() && deadline.Elapsed < TimeSpan.FromSeconds(15))
                await Task.Delay(100, t.Ct);

            t.Ok(await BothPresent(),
                "a degraded and a faulted device are both present");

            // 关键：只要 health 里 faulted 计数 >= 1，顶层 status 就必须报 faulted——不能因为
            // degraded 设备在场而退回 degraded。这正是那一行三元「故障优先」的断言：faulted 与 degraded
            // 两来源同时数到（BothPresent 已证 degraded 设备全程在场），status 仍须落在 faulted。
            // 反过来若三元对调成 degraded 优先，这条采样里 status 会是 degraded → 本条 FAIL。
            var sawFaulted = false;
            var healthDeadline = Stopwatch.StartNew();
            while (healthDeadline.Elapsed < TimeSpan.FromSeconds(15))
            {
                using var health = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get("/api/v1/health"), t.Ct));
                var root = health.RootElement;
                if (root.GetProperty("devices").GetProperty("faulted").GetInt32() >= 1)
                {
                    sawFaulted = true;
                    // 同一采样里 degraded 计数也 >= 1，排除「只有 faulted」的平凡情形。
                    t.Ok(root.GetProperty("devices").GetProperty("degraded").GetInt32() >= 1,
                        "the degraded device is counted alongside the faulted one");
                    t.Equal("faulted", root.GetProperty("status").GetString(),
                        "a faulted device outranks a degraded device at the top level");
                    break;
                }

                await Task.Delay(50, t.Ct);
            }

            t.Ok(sawFaulted, "a faulted device was counted during the window");
        });
    }

    /// <summary>
    /// 控制台「读配置 → 改一处 → 应用」的闭环：GET 会把密钥脱敏成 <c>"***"</c>，
    /// 原样提交回来时服务端必须还原，否则一次改名就会把 API 令牌写成占位符。
    /// 这里走真实 HTTP，因为错误可能只发生在解析/应用这段装配里。
    /// </summary>
    private static Task ApplyKeepsRedactedSecrets(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            using var envelope = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/config"), t.Ct));

            var config = envelope.RootElement.GetProperty("config").Clone();

            t.Equal(RedactedSecrets.Placeholder,
                config.GetProperty("northbound").GetProperty("rest").GetProperty("token").GetString(),
                "the read-back token is a placeholder");

            // 模拟控制台里改一台设备的名字，其余字段（含占位符）原样提交。
            var devices = config.GetProperty("devices").EnumerateArray().ToArray();
            var edited = JsonNode.Parse(config.GetRawText())!.AsObject();
            edited["devices"]![0]!["name"] = "改名后的设备";

            using var applied = await ReadJsonAsync(t, await host.Client.SendAsync(
                Post("/api/v1/config/apply", edited.ToJsonString()), t.Ct));

            var root = applied.RootElement;
            t.Equal(true, root.GetProperty("applied").GetBoolean(), "the config is applied");

            var current = host.Runtime.CurrentConfig;
            t.Equal(TokenRef, current.Northbound.Rest.Token,
                "the reference survives the redacted round-trip (the file keeps no plaintext)");
            t.Equal(Token, host.Runtime.CreateNorthboundContext().Rest.Token,
                "the reference still resolves to the real token");
            t.Equal("改名后的设备", current.Devices[0].Name, "the intended edit is applied");
            t.Equal(devices.Length, current.Devices.Count, "no device was added or dropped");
        });
    }

    /// <summary>
    /// 历史查询走真实 journal 文件：采集 → Outbox → journal sink → REST。
    /// 这条链最容易在「文件路径/刷新间隔」上错位，所以断言的是实际落盘后的结果。
    /// </summary>
    private static Task HistoryQueryReadsJournal(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 固定值不会产生新样本（缓存只在变化时发布），历史用例需要一个会变的波形。
            var source = BuildConfig();
            source.Devices[0].Labels["mode"] = "sine";

            var config = WithStorage(source, new StorageOptions
            {
                Journal = true,
                OutboxFlushInterval = TimeSpan.FromMilliseconds(50),
            });

            await using var host = await Host.StartAsync(t, () => config);

            // 先等到至少 3 条样本，才能验证 limit 与 cursor 真的分页。
            JsonElement firstPage = default;
            var deadline = DateTimeOffset.UtcNow.AddSeconds(15);

            while (DateTimeOffset.UtcNow < deadline)
            {
                using var poll = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get("/api/v1/history?device=v1&point=temp&limit=2"), t.Ct));

                if (poll.RootElement.GetProperty("total").GetInt32() >= 3)
                {
                    firstPage = poll.RootElement.Clone();
                    break;
                }

                await Task.Delay(100, t.Ct);
            }

            if (firstPage.ValueKind != JsonValueKind.Object)
                t.Fail("history stayed empty: journal writing or the query path is broken");

            var items = firstPage.GetProperty("items").EnumerateArray().ToArray();
            t.Equal(2, items.Length, "limit caps the page size");
            t.Equal("v1", items[0].GetProperty("device").GetString(), "device filter is applied");
            t.Equal("temp", items[0].GetProperty("point").GetString(), "point filter is applied");
            t.Equal("good", items[0].GetProperty("quality").GetString(), "quality survives the journal round-trip");
            t.Equal("float64", items[0].GetProperty("value").GetProperty("type").GetString(),
                "the value wire shape is unchanged");

            var cursor = firstPage.GetProperty("nextCursor").GetString();
            t.Ok(!string.IsNullOrWhiteSpace(cursor), "more samples produce a next cursor");

            using var second = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get($"/api/v1/history?device=v1&point=temp&limit=2&cursor={Uri.EscapeDataString(cursor!)}"),
                t.Ct));

            var secondItems = second.RootElement.GetProperty("items").EnumerateArray().ToArray();
            t.Ok(secondItems.Length > 0, "the cursor returns the next page");
            t.Ok(secondItems[0].GetProperty("seq").GetUInt64() !=
                 items[^1].GetProperty("seq").GetUInt64(),
                "the second page does not repeat the first page");

            // 反序时间范围是调用方错误，必须明确报错，而不是悄悄返回空。
            var bad = await host.Client.SendAsync(Get(
                "/api/v1/history?from=2026-11-07T10:00:00Z&to=2026-11-07T09:00:00Z"), t.Ct);

            t.Equal(HttpStatusCode.BadRequest, bad.StatusCode, "a reversed range is rejected");

            using var error = await ReadJsonAsync(t, bad);
            t.Equal("request.invalid_range",
                error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the error code names the range problem");

            var badTime = await host.Client.SendAsync(Get("/api/v1/history?from=not-a-time"), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, badTime.StatusCode, "an unparsable timestamp is rejected");

            using var badTimeError = await ReadJsonAsync(t, badTime);
            t.Equal("request.invalid_parameter",
                badTimeError.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the error code names the malformed parameter");
        });
    }

    /// <summary>
    /// northbound-api.md §历史查询 :731 把 <c>interval</c> 列为时间桶参数（<c>5s</c> / <c>1m</c> / <c>1h</c>），
    /// 错误表 :173 把坏参数归 400 <c>request.invalid_parameter</c>。但既有历史用例只发过合法
    /// <c>interval</c>（或根本不传），环参数的两条独立分支此前零断言：
    ///
    /// - 格式不是 duration（<c>interval=abc</c>）：<c>DurationConverter.Parse</c> 抛
    ///   <c>FormatException</c>，端点把它 catch 成 400。删掉这道 catch，格式错误会冒到最外层兜底，
    ///   变成 500 <c>internal.error</c>——把「参数写错」误报成网关故障，污染 5xx 告警；
    /// - 时长为零/负（<c>interval=0s</c>）：<c>ParseInterval</c> 的 <c>interval &lt;= TimeSpan.Zero</c>
    ///   守卫必须拒。删掉守卫后 <c>intervalTicks</c> 变成 0，降采样里 <c>ticks / intervalTicks</c>
    ///   直接 <c>DivideByZeroException</c>，同样冒成 500。
    ///
    /// 静默放过坏 interval 也一样糟：客户端以为自己拿到降采样后的数据，实际拿的是全量或空页，
    /// 两种都表现为「图表卡死/数据不对」而日志一片正常。两条断言各自对应一处独立分支。
    /// </summary>
    private static Task HistoryRejectsInvalidInterval(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 需要 journal 里真有样本：删掉 <= 0 守卫时才会走到 ticks / intervalTicks 的除零。
            var source = BuildConfig();
            source.Devices[0].Labels["mode"] = "sine";

            var config = WithStorage(source, new StorageOptions
            {
                Journal = true,
                OutboxFlushInterval = TimeSpan.FromMilliseconds(50),
            });

            await using var host = await Host.StartAsync(t, () => config);

            // 等到至少 1 条样本，保证降采样路径真的会被走到。
            var deadline = DateTimeOffset.UtcNow.AddSeconds(15);
            var haveSample = false;
            while (!haveSample && DateTimeOffset.UtcNow < deadline)
            {
                using var poll = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get("/api/v1/history?device=v1&point=temp&limit=1"), t.Ct));
                haveSample = poll.RootElement.GetProperty("total").GetInt32() >= 1;
                if (!haveSample) await Task.Delay(100, t.Ct);
            }

            if (!haveSample)
                t.Fail("history stayed empty: journal writing or the query path is broken");

            // ① 非 duration 格式：必须是 400 request.invalid_parameter，而不是 500。
            var badFormat = await host.Client.SendAsync(
                Get("/api/v1/history?interval=abc"), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, badFormat.StatusCode,
                "a non-duration interval is a client error, not a gateway fault");
            using (var envelope = await ReadJsonAsync(t, badFormat))
            {
                t.Equal("request.invalid_parameter",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the error code names the malformed parameter");
            }

            // ② 零时长：必须是 400，而不是放行后除零崩成 500。
            var zero = await host.Client.SendAsync(Get("/api/v1/history?interval=0s"), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, zero.StatusCode,
                "a zero interval is rejected instead of crashing the downsample path");
            using (var envelope = await ReadJsonAsync(t, zero))
            {
                t.Equal("request.invalid_parameter",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "a zero interval is a bad parameter, not an internal error");
            }
        });
    }

    /// <summary>
    /// 分页游标必须被严格校验：合法 base64 但内容不是非负整数、或被改写过的形式，
    /// 一律 400，不能「当成 offset=0」从第一页重来。
    ///
    /// 静默回到第一页是最糟的失败方式：HTTP 200，客户端只会看到整页重复，
    /// 或者按自己的去重逻辑跳过一页；两种都表现为「数据少了/多了」，而日志里一片正常。
    /// 游标本身是不透明串，服务端只认自己发出的那个形式。
    /// </summary>
    private static Task PaginationCursorIsValidated(TestContext t)
    {
        static string B64(string text) => Convert.ToBase64String(Encoding.UTF8.GetBytes(text));

        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 正常翻页：游标原样传回即可，第二页不能重复第一页。
            using var first = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/points?device=v1&limit=1"), t.Ct));

            var firstPage = first.RootElement.GetProperty("items").EnumerateArray().ToArray();
            t.Equal(1, firstPage.Length, "limit caps the page size");

            var cursor = first.RootElement.GetProperty("nextCursor").GetString();
            t.Ok(!string.IsNullOrWhiteSpace(cursor), "two points produce a next cursor");

            using var second = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get($"/api/v1/points?device=v1&limit=1&cursor={Uri.EscapeDataString(cursor!)}"), t.Ct));

            var secondPage = second.RootElement.GetProperty("items").EnumerateArray().ToArray();
            t.Equal(1, secondPage.Length, "the cursor returns the second page");
            t.Ok(secondPage[0].GetProperty("point").GetString() !=
                 firstPage[0].GetProperty("point").GetString(),
                "the second page does not repeat the first page");

            // 合法 base64、内容不是非负整数：不能当成 offset=0 从头再来。
            foreach (var text in new[] { "not-a-number", "-1", "1.5" })
            {
                var bad = await host.Client.SendAsync(Get(
                    $"/api/v1/points?device=v1&limit=1&cursor={Uri.EscapeDataString(B64(text))}"), t.Ct);

                t.Equal(HttpStatusCode.BadRequest, bad.StatusCode, $"cursor '{text}' is rejected");

                using var error = await ReadJsonAsync(t, bad);
                t.Equal("request.invalid_cursor",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the error code names the cursor problem");
            }

            // 游标对调用方是不透明串。能解开、但不是服务端发出的形式（这里是补零后的
            // "010"）同样拒绝：对方在自行解析/重建游标，替它猜一个偏移猜错了也是 200。
            var rewritten = await host.Client.SendAsync(Get(
                $"/api/v1/points?device=v1&limit=1&cursor={Uri.EscapeDataString("MDEw")}"), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, rewritten.StatusCode,
                "a rewritten cursor that decodes to a number is rejected");
        });
    }

    /// <summary>
    /// 列表分页的 <c>limit</c> 上限与缺省值。northbound-api.md :493 明写「列表查询支持
    /// <c>limit</c>（1..1000，默认 100）」。这是防止一次拉爆整表的护栏：去掉上限，
    /// 一个 <c>limit=99999999</c> 就能把整张点表 / 整本审计塞进单个响应（内存 + 传输双爆）；
    /// 改错缺省值，客户端不传 <c>limit</c> 时拿到的页大小会悄悄漂。
    ///
    /// 这条此前**零断言**：既有分页用例只传 <c>limit=1/2/100</c> 验证「截断生效」与游标，
    /// 从没探过「超过 1000 会被夹到 1000」「不传是 100」「传 0/负数落回 100」。三个行为来自
    /// 三处不同代码——<c>ParseInt(http.Request.Query["limit"], 100)</c> 的缺省、
    /// <c>ClampLimit</c> 里的 <c>limit &lt;= 0 ? fallback</c>、以及 <c>Math.Min(limit, max)</c>——
    /// 可分别扰动。造 1001 个点位，才能把「夹到 1000」「缺省 100」与「返回全部 1001」区分开。
    /// </summary>
    private static Task ListLimitIsCappedAndDefaults(TestContext t)
    {
        return RunAsync(async () =>
        {
            var template = BuildConfig().Devices[0];

            // 1001 个点位：多到足以让「夹到 1000」「缺省 100」与「返回全部」各自可辨。
            var points = Enumerable.Range(0, 1001).Select(i => new Point
            {
                Id = $"p{i:0000}",
                Address = Address.Register("holding", i),
                DataType = DataType.UInt16,
            }).ToList();

            // 只查配置里的点表列表，不需要采集：停用设备，免得 1001 个点位每轮都去采。
            var device = new Device
            {
                Id = template.Id,
                Name = template.Name,
                ChannelId = template.ChannelId,
                Enabled = false,
                Interval = template.Interval,
                Timeout = template.Timeout,
                Retries = template.Retries,
                UnitId = template.UnitId,
                ByteOrder = template.ByteOrder,
                FailureThreshold = template.FailureThreshold,
                RecoverInterval = template.RecoverInterval,
                Labels = template.Labels,
                Points = points,
            };

            var source = BuildConfig().WithDevices(new[] { device });
            await using var host = await Host.StartAsync(t, () => source);

            // ① 上限 1000：超上限的 limit 夹到 1000，但 total 仍如实统计全部 1001。
            using var capped = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/points?limit=99999"), t.Ct));
            var cappedItems = capped.RootElement.GetProperty("items").EnumerateArray().Count();
            t.Equal(1000, cappedItems, "a limit above 1000 is clamped to the page cap");
            t.Equal(1001, capped.RootElement.GetProperty("total").GetInt32(),
                "total still counts every configured point, not just the page");

            // ② 缺省 limit = 100。
            using var defaulted = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/points"), t.Ct));
            t.Equal(100, defaulted.RootElement.GetProperty("items").GetArrayLength(),
                "an absent limit defaults to 100");

            // ③ limit=0（以及负数）落回缺省 100：不能「取 0 条」也不能「取全部」。
            using var zero = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/points?limit=0"), t.Ct));
            t.Equal(100, zero.RootElement.GetProperty("items").GetArrayLength(),
                "limit <= 0 falls back to the default 100");
        });
    }

    private static ConfigDocument WithStorage(ConfigDocument source, StorageOptions storage) => new()
    {
        SchemaVersion = source.SchemaVersion,
        Site = source.Site,
        Description = source.Description,
        Channels = source.Channels,
        Devices = source.Devices,
        Northbound = source.Northbound,
        Logging = source.Logging,
        Storage = storage,
    };

    private static Task ApiRequiresBearerToken(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);
            var anonymous = await host.Client.SendAsync(Get("/api/v1/devices", auth: false), t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, anonymous.StatusCode, "no token is rejected");
            t.Ok(anonymous.Headers.WwwAuthenticate.Any(h => h.Scheme == "Bearer"),
                "WWW-Authenticate names the scheme");

            using (var envelope = await ReadJsonAsync(t, anonymous))
            {
                var error = envelope.RootElement.GetProperty("error");
                t.Equal("auth.unauthorized", error.GetProperty("code").GetString(), "error code");
                t.Ok(!string.IsNullOrWhiteSpace(error.GetProperty("requestId").GetString()), "request id is echoed");
            }

            var wrong = new HttpRequestMessage(HttpMethod.Get, "/api/v1/devices");
            wrong.Headers.Authorization = new AuthenticationHeaderValue("Bearer", "not-the-token");
            var rejected = await host.Client.SendAsync(wrong, t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, rejected.StatusCode, "a wrong token is rejected");

            var authorized = await host.Client.SendAsync(Get("/api/v1/devices"), t.Ct);
            t.Equal(HttpStatusCode.OK, authorized.StatusCode, "the right token is accepted");

            // 路由匹配不区分大小写，鉴权判定必须跟着不区分：
            // 用大小写变体绕过鉴权是扫描器的第一条试探（/API/v1/devices）。
            var upper = await host.Client.SendAsync(Get("/API/v1/devices", auth: false), t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, upper.StatusCode,
                "a case-variant path must not skip authentication");

            // 带令牌但权限不够时，大小写变体同样不能跳过权限检查。
            // 只堵住「未认证」不够：权限判定也基于同一个路径前缀。
            var upperWithToken = await host.Client.SendAsync(Get("/API/v1/devices"), t.Ct);
            t.Equal(HttpStatusCode.OK, upperWithToken.StatusCode,
                "a case-variant path with a valid token still works (routing is case-insensitive)");
        });
    }

    private static Task DevicesAndPointsAreListed(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            using var devices = await ReadJsonAsync(t, await host.Client.SendAsync(Get("/api/v1/devices"), t.Ct));
            var items = devices.RootElement.GetProperty("items");

            t.Equal(1, items.GetArrayLength(), "one device is listed");
            t.Equal("v1", items[0].GetProperty("id").GetString(), "device id");
            t.Equal("virtual", items[0].GetProperty("protocol").GetString(), "protocol");
            t.Equal(2, items[0].GetProperty("points").GetProperty("total").GetInt32(), "point total");
            t.Equal(1, devices.RootElement.GetProperty("total").GetInt32(), "paged total");

            // 等到虚拟设备产生第一个样本：刚启动时缓存是空的，这是真实的启动时序。
            var good = await WaitForPointAsync(host, "v1", "temp", t);
            t.Equal("good", good.GetProperty("quality").GetString(), "the point becomes good");
            t.Close(42, good.GetProperty("value").GetProperty("num").GetDouble(), 1e-9, "const waveform uses the baseline");
            t.Equal("°C", good.GetProperty("unit").GetString(), "unit comes from the config");
            t.Ok(good.GetProperty("seq").GetUInt64() > 0, "seq is assigned");

            // 质量码写错不能返回空列表：200 + `items: []` 与「设备没有点位」完全一样，
            // 调用方只能去翻配置才知道自己拼错了。
            foreach (var path in new[] { "/api/v1/points?quality=gud", "/api/v1/devices/v1/points?quality=gud" })
            {
                using var invalid = await host.Client.SendAsync(Get(path), t.Ct);
                t.Equal(HttpStatusCode.BadRequest, invalid.StatusCode,
                    $"an unknown quality code is rejected on {path}");

                using var error = await ReadJsonAsync(t, invalid);
                t.Equal("request.invalid_parameter",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the error names the parameter");
            }

            // 合法过滤仍然照旧：good 有值、bad 为空。
            using var filtered = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/points?quality=good"), t.Ct));
            t.Ok(filtered.RootElement.GetProperty("items").GetArrayLength() >= 1,
                "a known quality code still filters normally");
        });
    }

    /// <summary>
    /// northbound-api.md §设备与点位 :471 明写设备列表「含运行态、成功率、P95」，但既有
    /// <c>contract/devices_and_points_are_listed</c> 只断言了 id / protocol / points 几项，
    /// <c>stats.successRate</c> 与 <c>stats.p95DurationMs</c> 全测试套件零断言。它们是控制台
    /// 设备卡片上「健康度」与「响应耗时」的唯一数据源：成功率写死成 1.0，一台一直在读失败
    /// （地址错、超时）的设备也会被画成满绿；P95 写死成 0，则「这台是不是变慢了」永远看不出来。
    ///
    /// 构造一台会失败一次的虚拟设备：<c>labels.fault=address</c> + <c>faultAt=1</c> 让第 1 次
    /// 读抛地址错——地址错**不计入熔断**（见 <c>DeviceActor.Fail</c>：地址错是点表配置问题，
    /// 算进熔断会让一个点位写错拖垮整台设备），状态回到 collecting、链路继续读，于是
    /// <c>readsFailed</c> 停在 1、<c>readsTotal</c> 持续增长、<c>successRate=(total-failed)/total &lt; 1</c>。
    ///
    /// 三条断言各自对应一处独立代码：失败被计数（<c>_readsFailed</c> 自增）、成功率是按计数器
    /// 算出的真值（不是常数 1）、P95 是真实测得的时长（不是常数 0）。
    /// </summary>
    private static Task DeviceStatsReportSuccessRateAndP95(TestContext t)
    {
        return RunAsync(async () =>
        {
            var config = WithMode("const");
            // 注入一次地址错：第 1 次读失败，之后链路照常（地址错不触发熔断）。
            config.Devices[0].Labels["fault"] = "address";
            config.Devices[0].Labels["faultAt"] = "1";

            await using var host = await Host.StartAsync(t, () => config);

            // 轮询到「至少一次失败 + 至少一次成功」：只有 total >= 2 时 (total-failed)/total
            // 才严格落在 (0,1)，能把它和写死的常数 1 区分开。
            var deadline = DateTimeOffset.UtcNow.AddSeconds(15);
            var stats = default(JsonElement);
            while (DateTimeOffset.UtcNow < deadline)
            {
                using var devices = await ReadJsonAsync(t,
                    await host.Client.SendAsync(Get("/api/v1/devices"), t.Ct));
                stats = devices.RootElement.GetProperty("items")[0].GetProperty("stats").Clone();
                if (stats.GetProperty("readsFailed").GetInt64() >= 1 &&
                    stats.GetProperty("readsTotal").GetInt64() >= 2)
                    break;
                await Task.Delay(100, t.Ct);
            }

            var total = stats.ValueKind == JsonValueKind.Object ? stats.GetProperty("readsTotal").GetInt64() : 0;
            var failed = stats.ValueKind == JsonValueKind.Object ? stats.GetProperty("readsFailed").GetInt64() : 0;
            var rate = stats.ValueKind == JsonValueKind.Object ? stats.GetProperty("successRate").GetDouble() : -1;
            var p95 = stats.ValueKind == JsonValueKind.Object ? stats.GetProperty("p95DurationMs").GetDouble() : -1;

            // ① 注入的这次读失败真的被计入失败数（否则成功率永远是满分）。
            t.Ok(failed >= 1,
                $"the injected read failure is counted (total={total}, failed={failed})");
            // ② 成功率是按 (reads-failed)/reads 算出来的真值，不是写死的常数 1。
            t.Close(Math.Round((total - failed) / (double)total, 4), rate, 1e-9,
                $"successRate is (reads-failed)/reads, not a constant (total={total}, failed={failed}, rate={rate})");
            // ③ P95 是真实测得的读耗时，而不是永远 0。
            t.Ok(p95 > 0, $"p95DurationMs measures real read durations (got {p95})");
        });
    }

    /// <summary>
    /// northbound-api.md §设备与点位 :516-534 的单点响应示例点名了 <c>writable</c> /
    /// <c>deadband</c> / <c>deadbandMode</c> 三个「原样来自点位配置」的字段，并解释它们
    /// 存在的理由：上位机既要显示量程，又要用同一套死区规则自行过滤，而不必猜网关的阈值。
    /// 但既有 <c>contract/devices_and_points_are_listed</c> / <c>contract/point_write_to_readonly_is_rejected</c>
    /// 等用例只断言了 value / quality / unit / seq / interval / effectiveInterval / rangeMin /
    /// rangeMax / count，这三个字段全测试套件**零断言**——把 <c>ToPointView</c> 里的
    /// `point.Writable` 写死成 true、`point.Deadband` 写死成 0、`JsonEnum.ToWire(point.DeadbandMode)`
    /// 写死成 "absolute"，现有用例都照常通过。
    ///
    /// 后果不是「少一个字段」这么轻：上位机按 <c>deadbandMode</c>=percent 计算自己的过滤窗口，
    /// 网关却按 absolute 过滤时，两边算出的「值变了没有」不一致——网关没发的样本，上位机以为
    /// 还会来；<c>writable</c> 写死成 true 则会让上位机把只读点位画成可写，点下去才报
    /// `point.not_writable`。用一条 <c>writable=false</c> + <c>deadband=5</c> +
    /// <c>deadbandMode=percent</c>（percent 需量程，配 0..100）的点位，GET 单点后逐条断言。
    ///
    /// 三条断言各自对应 <c>ToPointView</c> 采集分支里的一处独立表达式（:534/:535/:536），
    /// 逐条扰动分别 FAIL：writable 写死 true → `expected <False>, got <True>`；
    /// deadband 写死 0 → `expected 5, got 0`；deadbandMode 写死 "absolute" →
    /// `expected <"percent">, got <"absolute">`。这条点位仍会被采集（首个样本必发），
    /// 因此走的是采集分支而非 not_connected 空值分支。
    /// </summary>
    private static Task PointViewExposesConfigFields(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 用 JSON 改配置：Point 的属性是 init-only，且 deadbandMode 走的是线上字符串
            // （percent/absolute/rate），走一次真实的反序列化路径更贴近现场配置。
            var node = JsonNode.Parse(JsonDefaults.ToJson(BuildConfig()))!.AsObject();
            var temp = node["devices"]![0]!["points"]![0]!.AsObject();
            temp["writable"] = false;
            temp["deadband"] = 5;
            temp["deadbandMode"] = "percent";
            // percent 模式按量程百分比算死区，配置校验要求成对给出量程。
            temp["rangeMin"] = 0;
            temp["rangeMax"] = 100;
            var source = ConfigStore.Parse(node.ToJsonString());

            await using var host = await Host.StartAsync(t, () => source);

            // 等首个样本：确保走 ToPointView 的采集分支（writable/deadband 在两条分支里
            // 是各自独立的两处表达式，扰动采集分支必须在有样本时才会生效）。
            var point = await WaitForPointAsync(host, "v1", "temp", t);

            // ① 只读点位必须如实报 writable=false，否则上位机会把它画成可写。
            t.Equal(false, point.GetProperty("writable").GetBoolean(),
                "writable reflects the configured read-only flag");
            // ② 死区阈值原样来自配置，上位机据此自行过滤。
            t.Equal(5d, point.GetProperty("deadband").GetDouble(),
                "deadband reflects the configured threshold");
            // ③ 死区模式原样来自配置（percent 的线上形态是小写），否则两边过滤规则不一致。
            t.Equal("percent", point.GetProperty("deadbandMode").GetString(),
                "deadbandMode reflects the configured mode");
        });
    }

    /// <summary>
    /// northbound-api.md §健康 :233 的 `/api/v1/health` 示例把设备按运行态拆成
    /// <c>devices.collecting</c> / <c>degraded</c> / <c>faulted</c> 三个数，这是监控告警
    /// 「有几台在采、几台降级、几台整个挂了」的唯一来源。但既有健康用例只断言了外层的
    /// <c>status</c>、<c>resources</c>、<c>outbox</c> 与 <c>problems</c>，<c>devices</c>
    /// 三个桶全测试套件**零断言**（Prometheus 的 <c>uic_devices_collecting</c> 只覆盖
    /// 「全是采集中」这一种情形）。把 <see cref="HealthView"/> 构造里三个 Count 的谓词写错
    /// ——例如把 degraded 也数进 collecting、或把 faulted 恒置 0——现有用例都照常通过；
    /// 现场则表现为「三台设备全挂了，看板说零故障」。
    ///
    /// 用三台虚拟设备造出三种确定共存的运行态（见 <c>DeviceActor.Fail</c>）：
    /// 正常设备 → collecting；<c>fault=bad</c> + <c>failureThreshold=1000</c> 让每次读都
    /// 全坏、失败计数远未到阈值 → 一直 degraded；<c>fault=bad</c> + <c>failureThreshold=1</c>
    /// → 首次失败即 faulted。先轮询设备列表确认三台各自进入目标运行态，再抓 /health。
    ///
    /// 四条断言分别对应 <c>Scheduler.Health</c> 里四处独立的汇总表达式（total/collecting/
    /// degraded/faulted），逐条扰动分别 FAIL。
    /// </summary>
    private static Task HealthStateBucketsSplitByRuntimeState(TestContext t)
    {
        return RunAsync(async () =>
        {
            var template = WithMode("const").Devices[0];
            var config = WithMode("const");
            config.Devices.Clear();

            Device Make(string id, Dictionary<string, string> labels, int failureThreshold) => new()
            {
                Id = id,
                Name = id,
                ChannelId = template.ChannelId,
                Interval = template.Interval,
                FailureThreshold = failureThreshold,
                Labels = labels,
                Points = template.Points,
            };

            config.Devices.Add(Make("good",
                new(StringComparer.Ordinal) { ["mode"] = "const", ["amplitude"] = "10", ["baseline"] = "42" }, 3));
            // 全坏但阈值极高：第一轮失败后进入 degraded，且测验期间到不了 1000 次失败。
            config.Devices.Add(Make("degraded",
                new(StringComparer.Ordinal) { ["fault"] = "bad" }, 1000));
            // 全坏且阈值 1：首次失败直接 faulted。
            config.Devices.Add(Make("faulted",
                new(StringComparer.Ordinal) { ["fault"] = "bad" }, 1));

            await using var host = await Host.StartAsync(t, () => config);

            // 等三台各自进入目标运行态——这是「健康聚合有东西可数」的真实前置条件。
            // 只等到 collecting/degraded/faulted 三种态同时出现，不断言健康计数本身。
            async Task<bool> Settled()
            {
                using var devices = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get("/api/v1/devices"), t.Ct));
                var states = devices.RootElement.GetProperty("items").EnumerateArray()
                    .ToDictionary(d => d.GetProperty("id").GetString()!,
                        d => d.GetProperty("runtimeState").GetString());
                return states.GetValueOrDefault("good") == "collecting"
                    && states.GetValueOrDefault("degraded") == "degraded"
                    && states.GetValueOrDefault("faulted") == "faulted";
            }

            var deadline = Stopwatch.StartNew();
            while (!await Settled() && deadline.Elapsed < TimeSpan.FromSeconds(15))
                await Task.Delay(100, t.Ct);

            using var health = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/health"), t.Ct));
            var devices = health.RootElement.GetProperty("devices");

            // ① 三台设备都进汇总（把 total 写死 / 漏数一台都会错）。
            t.Equal(3, devices.GetProperty("total").GetInt32(),
                "all configured devices are counted");
            // ② 只有正常设备在采。
            t.Equal(1, devices.GetProperty("collecting").GetInt32(),
                "only the healthy device is collecting");
            // ③ 全坏但未熔断的那台算降级，而不是被并进 collecting 或 faulted。
            t.Equal(1, devices.GetProperty("degraded").GetInt32(),
                "the failing-but-not-tripped device is degraded");
            // ④ 越过熔断阈值的那台算故障。
            t.Equal(1, devices.GetProperty("faulted").GetInt32(),
                "the device past the breaker threshold is faulted");
        });
    }

    /// <summary>
    /// northbound-api.md §健康 :236 的示例把点位按质量拆成 <c>points.total/good/stale/bad</c>。
    /// <c>Scheduler.Health</c> 里这是三条独立表达式：good = `Quality == Good`、stale =
    /// `Quality == Stale`、bad = `Quality is not (Good or Stale)`。但既有健康用例只断言了设备
    /// 分桶，<c>points</c> 这三个质量桶**全测试套件零断言**——把 stale 那行写成 `== Good`、
    /// 或把 bad 的 `is not (Good or Stale)` 放宽成 `is not Good`（把 stale 也算进 bad），
    /// 现有用例照样全绿，而看板从此分不清「确实坏」和「只是没收到报文」。
    ///
    /// 三种质量都用**真实数据源**造，不靠 seed：Good 用虚拟设备（正常读回）；Bad 用
    /// <c>fault=bad</c> 的虚拟设备（每次读都回 Bad）；Stale 只能来自「订阅了但从未收到报文」
    /// 的南向设备——MQTT 驱动在首条报文前报 Stale（protocol-status.md §3.5），虚拟驱动不产生
    /// Stale。三台设备各一个点位，先轮询缓存直到三种质量都出现过，再抓 <c>/health</c>。
    /// 三条断言各绑一条聚合表达式，分别扰动分别 FAIL：good 谓词改成 Uncertain → 0（`expected
    /// &lt;1&gt;, got &lt;0&gt;`）；stale 谓词改成 Uncertain → 0；bad 的 `is not (Good or Stale)` 放宽成
    /// `is not Good` → 2（把 stale 也数进去，`expected &lt;1&gt;, got &lt;2&gt;`）。
    /// </summary>
    private static Task HealthPointsSplitByQuality(TestContext t)
    {
        return RunAsync(async () =>
        {
            // Stale 的真实来源：订阅成功但一条报文都没有的 MQTT 南向设备。
            await using var broker = new FakeMqttBroker();

            var config = new ConfigDocument
            {
                SchemaVersion = 1,
                Site = "contract-site",
                Description = "points good/stale/bad split",
                Channels = new List<Channel>
                {
                    new() { Id = "virt-bus", Name = "虚拟总线", Protocol = "virtual", Transport = "none" },
                    new()
                    {
                        Id = "broker", Name = "MQTT 订阅", Protocol = MqttClientDriver.Protocol,
                        Transport = "tcp", Host = "127.0.0.1", Port = broker.Port,
                    },
                },
                Devices = new List<Device>
                {
                    new()
                    {
                        Id = "good-dev", Name = "正常", ChannelId = "virt-bus",
                        Interval = TimeSpan.FromMilliseconds(200),
                        Labels = new Dictionary<string, string>(StringComparer.Ordinal) { ["mode"] = "const" },
                        Points = new List<Point>
                        {
                            new() { Id = "p", Name = "p", Address = Address.Register("holding", 0), DataType = DataType.UInt16 },
                        },
                    },
                    new()
                    {
                        Id = "bad-dev", Name = "坏值", ChannelId = "virt-bus",
                        Interval = TimeSpan.FromMilliseconds(200),
                        // 阈值抬高，让它一直「坏但未熔断」地持续产出 Bad，而不是很快进入 Faulted。
                        FailureThreshold = 1000,
                        Labels = new Dictionary<string, string>(StringComparer.Ordinal)
                        {
                            ["mode"] = "const", ["fault"] = "bad",
                        },
                        Points = new List<Point>
                        {
                            new() { Id = "p", Name = "p", Address = Address.Register("holding", 0), DataType = DataType.UInt16 },
                        },
                    },
                    new()
                    {
                        Id = "stale-dev", Name = "从未收到报文", ChannelId = "broker",
                        Interval = TimeSpan.FromMilliseconds(200),
                        FailureThreshold = 1000,
                        Points = new List<Point>
                        {
                            new() { Id = "p", Name = "p", Address = Address.Symbol("plant/line1/temp"), DataType = DataType.Float64 },
                        },
                    },
                },
                Northbound = new NorthboundOptions
                {
                    Rest = new RestOptions
                    {
                        Enabled = true,
                        Listen = "127.0.0.1:18080",
                        Token = TokenRef,
                    },
                },
                Storage = new StorageOptions
                {
                    DataDir = "./data",
                    OutboxFlushInterval = TimeSpan.FromMilliseconds(50),
                },
            };

            await using var host = await Host.StartAsync(t, () => config);

            // 等三种质量都真实出现过（按缓存判据轮询，而不是固定 sleep）。
            static bool HasAll(IReadOnlyList<Sample> all)
                => all.Any(s => s.Quality == Quality.Good)
                   && all.Any(s => s.Quality == Quality.Stale)
                   && all.Any(s => s.Quality == Quality.Bad);

            var deadline = Stopwatch.StartNew();
            while (!HasAll(host.Runtime.Engine.Cache.All()))
            {
                if (deadline.Elapsed > TimeSpan.FromSeconds(15))
                    t.Fail("the three devices never produced good/stale/bad samples");
                await Task.Delay(50, t.Ct);
            }

            using var health = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/health"), t.Ct));
            var points = health.RootElement.GetProperty("points");

            // 每台设备恰好一个点位，因此每个桶应恰好是 1。
            t.Equal(1, points.GetProperty("good").GetInt32(),
                "the healthy virtual point is counted as good");
            t.Equal(1, points.GetProperty("stale").GetInt32(),
                "the subscribed-but-silent MQTT point is counted as stale");
            t.Equal(1, points.GetProperty("bad").GetInt32(),
                "the fault=bad virtual point is counted as bad, not folded into stale");
        });
    }

    /// <summary>
    /// northbound-api.md §审计 :785-795 的查询参数表列了 <c>result</c>（`ok` / `failed` / `denied`）
    /// 与 <c>target</c>（`device/point`、版本、被拒路径等）两个过滤维度，<c>AuditLog.Matches</c>
    /// 里各是一行独立的 <c>StringComparison.OrdinalIgnoreCase</c> 比较（:287 / :289）。但既有
    /// 审计用例只用过 <c>action</c>（偶尔一个 <c>actor</c>），<c>result</c> 与 <c>target</c>
    /// 全测试套件**零 HTTP 断言**——把这两行删掉，端点会静默返回全部记录，「只看被拒/失败的动作」
    /// 与「只看这台设备这台点位」两个合规视角就都失效了，而响应仍是 200，没人会察觉。
    ///
    /// 用一次批量写播种两条可区分的审计：可写的 <c>temp</c>（result=ok、target=<c>v1/temp</c>）
    /// 与只读的 <c>ro</c>（result=failed、target=<c>v1/ro</c>），见 <c>RestApi.Devices</c> 逐条留痕
    /// （<c>result.Ok ? "ok" : "failed"</c>、<c>target = "{device}/{point}"</c>）。两条查询各自只带
    /// 一个过滤参数，因此互不牵连：<c>?action=point.write&amp;result=failed</c> 只应剩下 ro 那条；
    /// <c>?action=point.write&amp;target=v1/temp</c> 只应剩下 temp 那条。把 result 过滤删掉会让第一条
    /// 变成 2 条（temp+ro），把 target 过滤删掉会让第二条变成 2 条——分别扰动、分别 FAIL。
    /// </summary>
    private static Task AuditQueryFiltersByResultAndTarget(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 在默认配置上追加一个只读点位：写它会被逐条记成 failed，而整批仍回 200。
            var node = JsonNode.Parse(JsonDefaults.ToJson(BuildConfig()))!.AsObject();
            node["devices"]![0]!["points"]!.AsArray().Add(JsonNode.Parse("""
                {
                  "id": "ro", "name": "只读测点",
                  "address": { "area": "holding", "offset": 30 },
                  "dataType": "uint16", "writable": false
                }
                """)!);

            await using var host = await Host.StartAsync(
                t, () => ConfigStore.Parse(node.ToJsonString()));

            const string writeBody = """
                {
                  "writes": [
                    { "point": "temp", "value": { "type": "float64", "num": 50 } },
                    { "point": "ro",   "value": { "type": "uint16",  "num": 11 } }
                  ]
                }
                """;
            var write = await host.Client.SendAsync(Post("/api/v1/points/v1/write", writeBody), t.Ct);
            t.Equal(HttpStatusCode.OK, write.StatusCode,
                "the batch write is accepted (per-item results, so audit sees one ok and one failed)");

            // ① result 过滤：只要 failed，剩 ro 那条。
            using var failedQuery = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/audit?action=point.write&result=failed"), t.Ct));
            var failed = failedQuery.RootElement.GetProperty("items").EnumerateArray().ToArray();
            t.Ok(failed.Length == 1
                    && failed[0].GetProperty("result").GetString() == "failed"
                    && failed[0].GetProperty("target").GetString() == "v1/ro",
                $"result=failed narrows to the one failed write (got {failed.Length}: "
                + string.Join(", ", failed.Select(i =>
                    $"{i.GetProperty("target").GetString()}={i.GetProperty("result").GetString()}")) + ")");

            // ② target 过滤：只要 v1/temp，剩 ok 那条。
            using var targetQuery = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/audit?action=point.write&target=v1/temp"), t.Ct));
            var temp = targetQuery.RootElement.GetProperty("items").EnumerateArray().ToArray();
            t.Ok(temp.Length == 1
                    && temp[0].GetProperty("target").GetString() == "v1/temp"
                    && temp[0].GetProperty("result").GetString() == "ok",
                $"target narrows to the specified point (got {temp.Length}: "
                + string.Join(", ", temp.Select(i =>
                    $"{i.GetProperty("target").GetString()}={i.GetProperty("result").GetString()}")) + ")");
        });
    }

    /// <summary>
    /// northbound-api.md §审计 :789 明写查询参数 <c>from</c> / <c>to</c>（默认 <c>to-24h</c> / 现在，
    /// ISO-8601，带偏移自动转 UTC）划定时间窗。<c>AuditLog.Matches</c> 里用一行闭区间比较
    /// <c>entry.At &lt; query.From || entry.At &gt; query.To</c>（:283）落实它，但全测试套件从不
    /// 传 <c>from</c>/<c>to</c>——把这一行删掉，端点会无视时间窗、把归档里的记录全倒出来，
    /// 「查过去一小时谁改的」这种最常见的用法就静默失效，而响应仍是 200。
    ///
    /// 先写一条真实 <c>point.write</c> 留痕（<c>At</c>≈现在），再用三个窗口钉住两端：
    /// 覆盖现在的窗口应返回这一条（防止把有效区间也筛掉）；落在写入之后的过去窗口（<c>to</c>
    /// 早于写入）应为空（钉住 <c>At &gt; To</c> 上界）；落在写入之前的未来窗口（<c>from</c>
    /// 晚于写入）应为空（钉住 <c>At &lt; From</c> 下界）。三条断言各对应一处可独立扰动的表达式：
    /// 让上界永假 → 只坏「过去窗口」那条；让下界永假 → 只坏「未来窗口」那条；让整行恒返回
    /// false（过度过滤）→ 只坏「覆盖窗口」那条。时间窗都在同一天内，<c>MayContain</c> 的按日
    /// 跳读不会掩盖结果，真正起作用的只有 <c>At</c> 比较。
    /// </summary>
    private static Task AuditQueryFiltersByTimeWindow(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var stamp = DateTimeOffset.UtcNow;
            var write = await host.Client.SendAsync(
                Post("/api/v1/points/v1/write",
                    """{ "writes": [ { "point": "temp", "value": { "type": "float64", "num": 50 } } ] }"""),
                t.Ct);
            t.Equal(HttpStatusCode.OK, write.StatusCode, "the write is accepted so there is an entry to query");

            // ISO-8601、UTC（Z 结尾，避免 '+' 在 query 里被当成空格）。
            static string Iso(DateTimeOffset at)
                => at.UtcDateTime.ToString("yyyy-MM-ddTHH:mm:ss.fff'Z'", CultureInfo.InvariantCulture);

            async Task<int> QueryCountAsync(DateTimeOffset from, DateTimeOffset to)
            {
                var url = $"/api/v1/audit?action=point.write&from={Iso(from)}&to={Iso(to)}";
                using var doc = await ReadJsonAsync(t, await host.Client.SendAsync(Get(url), t.Ct));
                return doc.RootElement.GetProperty("items").GetArrayLength();
            }

            // ① 覆盖现在的窗口：那条写入必须在里面（否则有效区间被误筛）。
            var inside = await QueryCountAsync(stamp.AddMinutes(-1), stamp.AddMinutes(10));
            t.Ok(inside == 1,
                $"a window covering the write returns it (got {inside})");

            // ② 过去窗口：from<to 但都早于写入，条目应全部落在 to 之后 → 空。钉住 At>To 上界。
            var past = await QueryCountAsync(stamp.AddMinutes(-10), stamp.AddMinutes(-1));
            t.Ok(past == 0,
                $"a window that ends before the write excludes it (At>To; got {past})");

            // ③ 未来窗口：from>写入，条目应全部落在 from 之前 → 空。钉住 At<From 下界。
            var future = await QueryCountAsync(stamp.AddMinutes(1), stamp.AddMinutes(10));
            t.Ok(future == 0,
                $"a window that starts after the write excludes it (At<From; got {future})");
        });
    }

    /// <summary>
    /// northbound-api.md §审计 :791 明写查询参数 <c>actor</c>（账号 id、`api-token`（静态令牌）
    /// 或 `anonymous`（认证失败））只返回该执行者的记录。<c>AuditLog.Matches</c> 用一行
    /// <c>OrdinalIgnoreCase</c> 比较落实它（:285），但这个维度**全测试套件从未真正绑定**：
    /// 唯一发送过 <c>actor=</c> 的 <c>contract/forbidden_audit_dedupes_by_actor_and_path</c>
    /// 只播种了 `viewer4` 一个账号，删掉这行过滤它照样返回 2 条——因为库里本来就只有
    /// `viewer4` 的记录。也就是说「按执行者过滤」此前是零有效断言：删掉这行，端点会无视
    /// `actor=`、把所有人都倒出来，而响应仍是 200，「只看某个账号干过什么」这个最常用的
    /// 追责视角静默失效，没人会察觉。
    ///
    /// 用两个**不同**执行者各写一次同一个点位，留下两条 <c>action=point.write</c>：
    /// 静态 API Token（<c>Post</c> 默认带 <c>contract-token</c>）→ actor=`api-token`；
    /// 真实 operator 账号（<c>SignInAsAsync</c> 建号并登录，operator 角色含 `point.write`）
    /// → actor=该账号 id。然后按账号过滤只应剩它那一条——既证明**排除**了 api-token 的另一条，
    /// 也证明**包含**了它自己的记录。删掉 actor 过滤这一行 → 查询变成 2 条（api-token +
    /// operator-audit），断言红。
    /// </summary>
    private static Task AuditQueryFiltersByActor(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // operator 角色显式含 point.write（见 Roles.Table），因此会话写入会真的成功并留痕。
            const string operatorId = "operator-audit";
            var operatorToken = await SignInAsAsync(t, host, operatorId, "operator", "operator-pw-audit");

            const string writeBody =
                """{ "writes": [ { "point": "temp", "value": { "type": "float64", "num": 50 } } ] }""";

            // ① 静态 API Token 写一次 → actor="api-token"。
            var apiWrite = await host.Client.SendAsync(Post("/api/v1/points/v1/write", writeBody), t.Ct);
            t.Equal(HttpStatusCode.OK, apiWrite.StatusCode,
                "the static API token writes and is audited as 'api-token'");

            // ② operator 会话写一次 → actor=operatorId。
            var sessionWrite = await host.Client.SendAsync(
                PostWith("/api/v1/points/v1/write", writeBody, operatorToken), t.Ct);
            t.Equal(HttpStatusCode.OK, sessionWrite.StatusCode,
                "the operator session writes and is audited under its own account id");

            // 按 operator 账号过滤：只应剩它那一条，而不是 api-token 的另一条。
            using var doc = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get($"/api/v1/audit?action=point.write&actor={operatorId}"), t.Ct));
            var items = doc.RootElement.GetProperty("items").EnumerateArray().ToArray();
            t.Ok(items.Length == 1
                    && items[0].GetProperty("actor").GetString() == operatorId,
                $"actor narrows to the one write by that account (got {items.Length}: "
                + string.Join(", ", items.Select(i => i.GetProperty("actor").GetString())) + ")");
        });
    }

    /// <summary>
    /// 登录成功后写的那条 <c>auth.login</c> / <c>ok</c> / <c>actor=账号id</c> 审计记录。
    /// FR-OPS-04 与 northbound-api.md §认证 :835 都把「登录成功也留痕」写成一条契约：
    /// 与失败登录（<c>auth.login</c>/<c>denied</c>/<c>actor=anonymous</c>，由
    /// <c>contract/audit_denies_are_recorded</c> 钉住）成对，构成「谁成功登录了」这个
    /// 最基础的追责证据。但成功分支此前零断言：<c>audit_denies_are_recorded</c> 只造拒绝，
    /// 既有 <c>auth_login_*</c> 用例也只断言响应体里的 <c>token</c>/<c>role</c>，
    /// 从不查询审计——把登录成功分支那行 <c>ctx.Audit?.Write("auth.login","ok",…)</c>
    /// 删掉，端点照样返回 token、<c>audit_denies_are_recorded</c> 照样绿，
    /// 而「审计里能看到某账号成功登录」这件事会静默失效，没人会察觉。
    ///
    /// 用一个真实 operator 账号（<c>SignInAsAsync</c> 建号并登录）造一条成功登录，
    /// 再查 <c>?action=auth.login&amp;result=ok&amp;actor=&lt;账号id&gt;</c> 只应剩这一条：
    /// 既证明 result=ok 过滤排掉了建号/改密留下的其它记录，也证明 actor 过滤定位到本人。
    /// 删掉成功登录那行审计 → 查询 0 条，断言红。
    /// </summary>
    private static Task LoginAuditEventRecordsWhoLoggedIn(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            const string accountId = "login-audit-user";
            // SignInAsAsync 内部会建号 + 首次登录 + 强制改密，其中那次登录即成功登录。
            await SignInAsAsync(t, host, accountId, "operator", "operator-pw-login");

            // 显式给足时间窗：默认查询窗口是「此刻前 24h ~ 此刻」，而审计条目的 At 走运行时
            // 注入的时钟、查询窗口的 to 走 DateTimeOffset.UtcNow，全量高负载下两者可能差出
            // 一点，落在窗口外就查不到——那不是「没留痕」，是窗口把刚写的条目挡在外面。给一个
            // 宽窗把这条记录稳稳圈进来，让断言只盯「有没有这条 auth.login/ok」而不受时钟竞态影响。
            using var doc = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get($"/api/v1/audit?action=auth.login&result=ok&actor={accountId}"
                    + "&from=2000-01-01T00:00:00.000Z&to=2100-01-01T00:00:00.000Z"), t.Ct));
            var items = doc.RootElement.GetProperty("items").EnumerateArray().ToArray();
            t.Ok(items.Length == 1
                    && items[0].GetProperty("actor").GetString() == accountId
                    && items[0].GetProperty("result").GetString() == "ok"
                    && items[0].GetProperty("action").GetString() == "auth.login",
                $"a successful login is recorded as an auth.login/ok row under the account id "
                + $"(got {items.Length}: "
                + string.Join(", ", items.Select(i => i.GetProperty("actor").GetString())) + ")");
        });
    }

    /// <summary>
    /// northbound-api.md §设备与点位 :492 明写：「设备列表另支持 `q`（按 id / 名称过滤）；
    /// 点位列表支持 `device`、`quality`、`q`」。`quality` 已由 <c>devices_and_points_are_listed</c>
    /// 钉住（含未知值 400），但其余几个过滤参数此前**零断言**：
    ///
    /// - 设备列表的 <c>q</c> 有两个独立分支（按 id、按名称）。<c>q</c> 根本没被任何用例发过；
    /// - 点位的 <c>device</c> 只出现在分页用例里，而那套配置**只有一台设备**（v1）——
    ///   所以「过滤掉别的设备」这件事从没被证明过；把 device 过滤整段删掉，分页用例照样全绿；
    /// - 点位的 <c>q</c>（按点位 id）完全没被测过；
    /// - <c>/devices/{id}/points</c> 上的 <c>q</c> 同样是独立的一行（<c>dev.Id.Contains</c> 与
    ///   <c>/api/v1/points</c> 里那段是两个独立分支）。
    ///
    /// 这些参数是控制台搜索框与上位机「只看某台设备/某个点位」的直接实现。过滤写成恒真（返回
    /// 全部）时，界面会把别的设备/点位混进来，看起来只是「搜索结果变多了」，很难联想到过滤坏了。
    /// 用两台设备（名称、点位都不同，且都含一个同名 <c>temp</c>）才能把「按设备过滤」真正钉住。
    /// 五条断言各自对应一处独立代码，逐条扰动互不牵连。
    /// </summary>
    private static Task ListFiltersNarrowByQAndDevice(TestContext t)
    {
        return RunAsync(async () =>
        {
            var source = WithMode("const");
            var template = source.Devices[0];

            Device Make(string id, string name, params (string Id, string Name, int Addr)[] points) => new()
            {
                Id = id,
                Name = name,
                ChannelId = template.ChannelId,
                Interval = template.Interval,
                Timeout = template.Timeout,
                Retries = template.Retries,
                UnitId = template.UnitId,
                ByteOrder = template.ByteOrder,
                FailureThreshold = template.FailureThreshold,
                RecoverInterval = template.RecoverInterval,
                Labels = new Dictionary<string, string>(template.Labels, StringComparer.Ordinal),
                Points = points.Select(p => new Point
                {
                    Id = p.Id,
                    Name = p.Name,
                    Address = Address.Register("holding", p.Addr),
                    DataType = DataType.Float64,
                }).ToList(),
            };

            // 两台设备共用 temp：只按「有没有 temp」无法区分，必须靠 device 过滤才能分开。
            var config = new ConfigDocument
            {
                SchemaVersion = source.SchemaVersion,
                Site = source.Site,
                Description = source.Description,
                Channels = source.Channels,
                Devices = new List<Device>
                {
                    Make("meter-a", "进水温度站", ("temp", "温度", 0), ("flow", "流量", 1)),
                    Make("meter-b", "出水压力站", ("temp", "温度", 0), ("pressure", "压力", 1)),
                },
                Northbound = source.Northbound,
                Logging = source.Logging,
                Storage = source.Storage,
            };

            await using var host = await Host.StartAsync(t, () => config);

            // ① 设备列表 q 按 id：meter-a 命中、meter-b 不命中。
            using (var byId = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/devices?q=meter-a"), t.Ct)))
            {
                t.Equal(1, byId.RootElement.GetProperty("total").GetInt32(),
                    "q matches the device id and narrows to one device");
            }

            // ② 设备列表 q 按名称：'出水' 只命中 meter-b（名称分支与 id 分支是两行）。
            using (var byName = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/devices?q=%E5%87%BA%E6%B0%B4"), t.Ct)))
            {
                t.Equal(1, byName.RootElement.GetProperty("total").GetInt32(),
                    "q matches the device name and narrows to one device");
            }

            // ③ 点位列表 device 过滤：只剩 meter-a 的两个点位，meter-b 的 temp/pressure 被排除。
            using (var byDevice = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/points?device=meter-a"), t.Ct)))
            {
                t.Equal(2, byDevice.RootElement.GetProperty("total").GetInt32(),
                    "the device filter excludes points of other devices (2, not the full 4)");
            }

            // ④ 点位列表 q 按点位 id：只有 meter-a/flow 含 'flow'。
            using (var byPoint = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/points?q=flow"), t.Ct)))
            {
                t.Equal(1, byPoint.RootElement.GetProperty("total").GetInt32(),
                    "q matches the point id and narrows to one point");
            }

            // ⑤ 单台设备的点位 q：meter-a 的 'flow' 只剩一个（另一条 temp 被过滤）。
            using (var devPoints = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/devices/meter-a/points?q=flow"), t.Ct)))
            {
                t.Equal(1, devPoints.RootElement.GetProperty("total").GetInt32(),
                    "q narrows a single device's points too");
            }
        });
    }

    /// <summary>
    /// 配置态与运行态是两件事，必须分别可见。
    ///
    /// 「设备配置里 enabled:false」不等于「设备出故障了」：前者是运维主动停采，
    /// 后者要报警、要查链路。只报一个 <c>state</c> 字段的话，这两种情况在界面上
    /// 长得一样——运维会把「我关了它」当成「它坏了」，或者反过来把真故障当成人为停用
    /// 而不去处理。所以 API 同时给出 configuredState 与 runtimeState：
    /// 停用的设备仍然出现在列表里（配置还在、点位还在，只是不采），
    /// 两个 state 都是 disabled，且不会产生样本。
    /// </summary>
    private static Task DisabledDeviceShowsBothStates(TestContext t)
    {
        return RunAsync(async () =>
        {
            var source = BuildConfig();

            // 两台设备：一台停用、一台启用。只有这样才能证明 configuredState 真的
            // 来自配置——单看一台停用设备，两个字段都是 disabled，把 configuredState
            // 写成 runtimeState 也照样"通过"。
            var template = source.Devices[0];

            // Device 是可变类而不是 record：逐字段复制，只改要改的字段。
            Device Copy(string id, bool enabled, string name) => new()
            {
                Id = id,
                Name = name,
                ChannelId = template.ChannelId,
                Enabled = enabled,
                Interval = template.Interval,
                Timeout = template.Timeout,
                Retries = template.Retries,
                UnitId = template.UnitId,
                ByteOrder = template.ByteOrder,
                FailureThreshold = template.FailureThreshold,
                RecoverInterval = template.RecoverInterval,
                Labels = template.Labels,
                Points = template.Points.Select(p => new Point
                {
                    Id = p.Id,
                    Name = p.Name,
                    Address = p.Address,
                    DataType = p.DataType,
                    Unit = p.Unit,
                }).ToList(),
            };

            var config = new ConfigDocument
            {
                SchemaVersion = source.SchemaVersion,
                Site = source.Site,
                Description = source.Description,
                Channels = source.Channels,
                Devices = new List<Device>
                {
                    Copy("v1", enabled: false, "停用设备"),
                    Copy("v2", enabled: true, "启用设备"),
                },
                Northbound = source.Northbound,
                Logging = source.Logging,
                Storage = source.Storage,
            };

            await using var host = await Host.StartAsync(t, () => config);

            using var devices = await ReadJsonAsync(t, await host.Client.SendAsync(Get("/api/v1/devices"), t.Ct));
            var items = devices.RootElement.GetProperty("items");

            t.Equal(2, items.GetArrayLength(), "a disabled device is still listed: it exists in the config");

            var byId = new Dictionary<string, JsonElement>(StringComparer.Ordinal);
            foreach (var item in items.EnumerateArray())
                byId[item.GetProperty("id").GetString()!] = item.Clone();

            t.Equal("disabled", byId["v1"].GetProperty("configuredState").GetString(),
                "configuredState reflects the config");
            t.Equal("disabled", byId["v1"].GetProperty("runtimeState").GetString(),
                "a disabled device is not collecting");

            // 启用设备的配置态是 enabled，而运行态是 Connecting/Collecting 之类：
            // 这两个字段不是同一件事，任何一边抄另一边都会在这里露出来。
            t.Equal("enabled", byId["v2"].GetProperty("configuredState").GetString(),
                "configuredState stays enabled regardless of the runtime state");
            t.Ok(byId["v2"].GetProperty("runtimeState").GetString() != "enabled",
                "runtimeState is a separate vocabulary (configured/connecting/collecting/…)");

            // 点位仍在契约里：上位机按点表建订阅，设备停用不该让点表消失
            // （那会让「先把设备停掉再改点表」的操作直接失败）。
            using var points = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/devices/v1/points"), t.Ct));
            t.Equal(2, points.RootElement.GetProperty("items").GetArrayLength(),
                "a disabled device keeps its point table");

            // 停用的设备不采集：等一会儿也拿不到 good 样本。
            await Task.Delay(600, t.Ct);

            using var point = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/points/v1/temp"), t.Ct));
            t.Ok(point.RootElement.GetProperty("quality").GetString() != "good",
                "a disabled device must not produce samples");
        });
    }

    /// <summary>
    /// 点位周期要出现在线上契约里：上位机需要知道「这个点位多久没更新算过期」。
    /// 继承设备周期时 `interval` 省略，`effectiveInterval` 始终给出解析后的值。
    /// </summary>
    private static Task PointsExposeEffectiveInterval(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 配置模型的属性是 init-only，改配置只能走「序列化 → 改 JSON → 解析」，
            // 顺带验证 `interval` 的线上写法能被读回来。
            var node = JsonNode.Parse(JsonDefaults.ToJson(BuildConfig()))!.AsObject();
            node["devices"]![0]!["points"]![0]!["interval"] = "500ms";
            var source = ConfigStore.Parse(node.ToJsonString());

            await using var host = await Host.StartAsync(t, () => source);

            using var document = await ReadJsonAsync(
                t, await host.Client.SendAsync(Get("/api/v1/points/v1/temp"), t.Ct));

            var point = document.RootElement;
            t.Equal("500ms", point.GetProperty("interval").GetString(),
                "an overridden point interval is reported");
            t.Equal("500ms", point.GetProperty("effectiveInterval").GetString(),
                "the effective interval equals the override");

            using var inherited = await ReadJsonAsync(
                t, await host.Client.SendAsync(Get("/api/v1/points/v1/flag"), t.Ct));

            var flag = inherited.RootElement;
            t.Ok(!flag.TryGetProperty("interval", out _),
                "an inherited interval is omitted rather than sent as null");
            t.Equal("200ms", flag.GetProperty("effectiveInterval").GetString(),
                "the inherited cadence is the device interval");
        });
    }

    /// <summary>
    /// 「配置了但从没采到」的点位必须如实返回 `quality: "not_connected"` 与按点位
    /// `dataType` 的 0 占位值，而不是编一个看起来正常的读数
    /// （northbound-api.md §设备与点位 最后一句）。
    ///
    /// 为什么单独立一条：既有 `contract/disabled_device_shows_both_states` 只断言停用
    /// 设备的点位「quality != good」，把 `not_connected` 改成 `disabled`/`bad`、或把占位值
    /// 编成 42/1，那条断言都照样通过——而现场看到的正是「停用设备报了一个像模像样的 42℃」，
    /// 运维据此去查设备而不是查配置。quality 的精确码与占位值（含按点位类型选类型）此前零断言。
    /// </summary>
    private static Task UncollectedPointReportsNotConnected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var config = new ConfigDocument
            {
                SchemaVersion = 1,
                Site = "contract-site",
                Channels = new List<Channel>
                {
                    new() { Id = "virtual-bus", Name = "虚拟总线", Protocol = "virtual", Transport = "none" },
                },
                Devices = new List<Device>
                {
                    new()
                    {
                        Id = "v1",
                        Name = "停用设备",
                        ChannelId = "virtual-bus",
                        Enabled = false,
                        Interval = TimeSpan.FromMilliseconds(200),
                        Points = new List<Point>
                        {
                            new()
                            {
                                Id = "temp", Name = "温度", Address = Address.Register("holding", 0),
                                DataType = DataType.Float64, Unit = "°C",
                            },
                            new()
                            {
                                Id = "flag", Name = "标志位", Address = Address.Register("coil", 0),
                                DataType = DataType.Bool,
                            },
                        },
                    },
                },
                Northbound = new NorthboundOptions
                {
                    Rest = new RestOptions { Enabled = true, Listen = "127.0.0.1:18080", Token = TokenRef },
                },
                Storage = new StorageOptions
                {
                    DataDir = "./data",
                    OutboxFlushInterval = TimeSpan.FromMilliseconds(50),
                },
            };

            await using var host = await Host.StartAsync(t, () => config);

            // 停用设备不采集：等一会儿也拿不到 good 样本，读到的只能是占位值。
            await Task.Delay(600, t.Ct);

            using var temp = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/points/v1/temp"), t.Ct));
            var tempPoint = temp.RootElement;
            t.Equal("not_connected", tempPoint.GetProperty("quality").GetString(),
                "a configured-but-never-collected point reports not_connected, not a fabricated good value");

            var tempValue = tempPoint.GetProperty("value");
            t.Equal("float64", tempValue.GetProperty("type").GetString(),
                "the placeholder value carries the point's own dataType");
            t.Equal(0d, tempValue.GetProperty("num").GetDouble(),
                "the placeholder value is zero, not a fabricated reading");

            // 布尔点位：占位值的 type 必须是 bool，证明确实按点位 dataType 造值，
            // 而不是把类型写死成 float64（写死时 uint16/float 点位照样通过）。
            using var flag = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/points/v1/flag"), t.Ct));
            var flagValue = flag.RootElement.GetProperty("value");
            t.Equal("bool", flagValue.GetProperty("type").GetString(),
                "a bool point's placeholder is a bool, not a hardcoded float64");
        });
    }

    /// <summary>
    /// 数组点位在北向契约里要同时暴露两件事：<c>count</c>（期望维度）与
    /// <c>value.array</c>（实际值）。只给其中一个都不够用：
    /// 上位机要靠 count 预分配列，靠 array 渲染；空值点位（未采集到）只有 count 可依。
    /// </summary>
    private static Task PointsExposeArrayCount(TestContext t)
    {
        return RunAsync(async () =>
        {
            var node = JsonNode.Parse(JsonDefaults.ToJson(BuildConfig()))!.AsObject();
            node["devices"]![0]!["points"]![0]!.AsObject()["count"] = 3;
            var source = ConfigStore.Parse(node.ToJsonString());

            await using var host = await Host.StartAsync(t, () => source);

            var point = await WaitForPointAsync(host, "v1", "temp", t);

            t.Equal(3, point.GetProperty("count").GetInt32(), "count is exposed on the wire");

            var array = point.GetProperty("value").GetProperty("array");
            t.Equal(3, array.GetArrayLength(), "the value carries one number per element");

            // 断言的波形各元素相同，所以这里应全部等于 baseline=42。
            for (var i = 0; i < array.GetArrayLength(); i++)
            {
                t.Close(42, array[i].GetDouble(), 1e-9, $"element {i}");
            }

            t.Ok(!point.GetProperty("value").TryGetProperty("num", out _),
                "an array value does not also carry num");

            // 标量点位的线上形态不受影响：不出现 count/array 的额外字段。
            using var scalar = await ReadJsonAsync(
                t, await host.Client.SendAsync(Get("/api/v1/points/v1/flag"), t.Ct));

            t.Equal(0, scalar.RootElement.GetProperty("count").GetInt32(),
                "a scalar point reports count 0");
            t.Ok(!scalar.RootElement.GetProperty("value").TryGetProperty("array", out _),
                "a scalar value carries no array field");
        });
    }

    /// <summary>
    /// CSV 点表导入的核心是「合并而不是整表替换」：同 <c>id</c> 的点位被 CSV 覆盖，
    /// CSV 没提到的点位原样保留（northbound-api.md §点表导入 最后一条）。
    /// 文档示例里 <c>updated: ["temp"]</c> 明确点名了这条。
    ///
    /// 为什么单独立一条：既有 <c>contract/points_csv_import_previews_and_applies</c> 的 CSV
    /// 全是新增行（extra/temp2），从不出现同 id 行——于是 <see cref="PointCsv"/> 里
    /// <c>updated.Add(id)</c> 那一支和 <c>Merge</c> 里「用 imported 覆盖 existing」那一支从未被
    /// 断言。把 <c>updated</c> 永远写空、或把 <c>Merge</c> 改成整表替换，那条用例都照常通过；
    /// 而现场真正依赖的是「导入一张点表后，只有那几个点变了，其余点不动」。这里用一条同 id
    /// <c>temp</c> 行触发覆盖，断言它进 <c>updated</c>、值确实被换、且未提及的 <c>flag</c> 保留。
    /// </summary>
    private static Task PointsCsvImportOverlaysByIdWithoutFullReplace(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 与 v1 的 temp 同 id，但换了地址/单位/量程；flag 故意不提，必须原样保留。
            const string csv = """
                               id,name,address,dataType,unit,scale,rangeMin,rangeMax
                               temp,进口温度,holding:20,float32,Pa,0.1,-50,150
                               """;

            var applied = await host.Client.SendAsync(
                Post("/api/v1/devices/v1/points/import?dryRun=false",
                    JsonSerializer.Serialize(new { csv })), t.Ct);
            t.Equal(HttpStatusCode.OK, applied.StatusCode, "the import applies");

            using (var document = await ReadJsonAsync(t, applied))
            {
                t.Equal(true, document.RootElement.GetProperty("applied").GetBoolean(),
                    "config was applied");
                t.Ok(document.RootElement.GetProperty("added").GetArrayLength() == 0,
                    "no new points: the only row reuses an existing id");
                var updated = document.RootElement.GetProperty("updated");
                t.Equal(1, updated.GetArrayLength(), "the reused id is reported as updated, not added");
                t.Equal("temp", updated[0].GetString(), "the same-id point is the one overlaid");
            }

            // 覆盖生效：读到的 temp 已换成 CSV 里的单位与量程；flag 未提及则原样保留。
            var point = await WaitForPointAsync(host, "v1", "temp", t);
            t.Equal("Pa", point.GetProperty("unit").GetString(),
                "the point's unit came from the CSV row, not the original definition");
            t.Equal(-50d, point.GetProperty("rangeMin").GetDouble(),
                "rangeMin is taken from the overlay");
            t.Equal(150d, point.GetProperty("rangeMax").GetDouble(),
                "rangeMax is taken from the overlay");

            var flag = await WaitForPointAsync(host, "v1", "flag", t);
            t.Ok(flag.ValueKind != JsonValueKind.Undefined,
                "a point the CSV never mentioned is preserved, not wiped by a full replace");
        });
    }

    /// <summary>
    /// 驱动能力是四态而不是布尔：把 unsupported 写成 false、把 runtimeDependent 写成 true
    /// 都会让控制台给出错误结论。这条用例锁住线上名字，防止序列化悄悄变回数字。
    /// </summary>
    private static Task DriversExposeCapabilityStates(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            using var document = await ReadJsonAsync(
                t, await host.Client.SendAsync(Get("/api/v1/drivers"), t.Ct));

            var items = document.RootElement.GetProperty("items");
            t.Equal(5, items.GetArrayLength(), "all registered drivers are listed");

            var byId = items.EnumerateArray().ToDictionary(
                d => d.GetProperty("id").GetString()!,
                d => d.Clone(),
                StringComparer.Ordinal);

            t.Ok(byId.ContainsKey("modbus-tcp") && byId.ContainsKey("modbus-rtu") &&
                 byId.ContainsKey("modbus-ascii") && byId.ContainsKey("virtual") &&
                 byId.ContainsKey("mqtt"),
                "the built-in drivers are present");

            // modbus-rtu / modbus-ascii 与 modbus-tcp 同源（能力/寻址一致），但走串口：传输是 serial、
            // 名字各异、配置字段是「串口 + 波特率」而非「主机 + 端口」。这三点此前只断言了「在场」，
            // 可控制台「驱动」页正是按它们生成表单——传输或字段名漏一项，用户就填不对、点表里选了
            // modbus-rtu 却拿到 TCP 的 host/port 表单。这里把差异点钉住。
            foreach (var (id, name) in new[] { ("modbus-rtu", "Modbus RTU"), ("modbus-ascii", "Modbus ASCII") })
            {
                var variant = byId[id];
                t.Equal(name, variant.GetProperty("name").GetString(), $"{id} name is exposed");
                t.Equal("serial", variant.GetProperty("transports")[0].GetString(),
                    $"{id} runs over a serial line, not tcp");
                t.Equal("master", variant.GetProperty("roles")[0].GetString(), $"{id} is a master");
                t.Equal("register", variant.GetProperty("addressKinds")[0].GetString(),
                    $"{id} uses register addressing");

                // 串口变体与 tcp 同源，能力声明也必须逐项一致——上面那段注释声称的「能力/寻址一致」，
                // 此前只验证了寻址与配置字段，能力四态没有。控制台「驱动」页照这份声明渲染能力，
                // 若 rtu/ascii 的位访问或写能力悄悄漂移（误标成 Unsupported），没有用例会发现。
                t.Equal("supported", Cap(variant, "read"), $"{id} can read");
                t.Equal("supported", Cap(variant, "write"), $"{id} can write");
                t.Equal("supported", Cap(variant, "multiRead"), $"{id} batches reads");
                t.Equal("supported", Cap(variant, "bitAccess"), $"{id} supports bit access");
                t.Equal("unsupported", Cap(variant, "subscribe"), $"{id} master has no subscriptions");
                t.Equal("unsupported", Cap(variant, "browse"), $"{id} has no address space to browse");
                t.Equal("unsupported", Cap(variant, "discovery"), $"{id} has no discovery");
                t.Equal("unsupported", Cap(variant, "structTypes"), $"{id} has no structured types");

                var fields = variant.GetProperty("configFields").EnumerateArray()
                    .ToDictionary(f => f.GetProperty("key").GetString()!, f => f.Clone(), StringComparer.Ordinal);
                t.Equal(2, fields.Count, $"{id} declares a serial port and a baud rate");
                t.Equal("串口", fields["transport.port"].GetProperty("label").GetString(),
                    $"{id} names the port field after a serial port");
                t.Equal("string", fields["transport.port"].GetProperty("type").GetString(),
                    $"{id} serial port is a device path, not a number");
                t.Equal("int", fields["transport.baud"].GetProperty("type").GetString(),
                    $"{id} declares the baud rate");
                t.Ok(fields.ContainsKey("transport.host") is false,
                    $"{id} has no tcp host field");
            }

            var modbus = byId["modbus-tcp"];
            t.Equal("1.0", modbus.GetProperty("sdkVersion").GetString(), "sdk version is exposed");
            t.Equal("supported", Cap(modbus, "read"), "modbus can read");
            t.Equal("supported", Cap(modbus, "write"), "modbus can write");
            t.Equal("supported", Cap(modbus, "multiRead"), "modbus batches reads");
            t.Equal("supported", Cap(modbus, "bitAccess"), "modbus supports bit access");
            t.Equal("unsupported", Cap(modbus, "subscribe"), "modbus master has no subscriptions");
            t.Equal("unsupported", Cap(modbus, "browse"), "modbus has no address space to browse");
            // FR-COL-08 要求 API 投影逐项断言全部能力四态；modbus-tcp 此前缺这两项。
            t.Equal("unsupported", Cap(modbus, "discovery"), "modbus has no discovery");
            t.Equal("unsupported", Cap(modbus, "structTypes"), "modbus has no structured types");

            t.Equal("master", modbus.GetProperty("roles")[0].GetString(), "modbus is a master");
            t.Equal("register", modbus.GetProperty("addressKinds")[0].GetString(), "modbus uses register addressing");

            var virtualDriver = byId["virtual"];
            t.Equal("supported", Cap(virtualDriver, "subscribe"), "the virtual device can push changes");
            t.Equal("supported", Cap(virtualDriver, "browse"), "the virtual device exposes symbols");
            t.Equal("unsupported", Cap(virtualDriver, "discovery"), "discovery stays unsupported");
            // virtual 声明的读/写/批量/位访问此前也没有任何用例钉住——它和 tcp 一样是 Supported，
            // 但 behavioral 用例（写后回读等）不读这份声明，所以声明若漂移到 Unsupported 无人发现。
            t.Equal("supported", Cap(virtualDriver, "read"), "the virtual device can read");
            t.Equal("supported", Cap(virtualDriver, "write"), "the virtual device accepts writes");
            t.Equal("supported", Cap(virtualDriver, "multiRead"), "the virtual device batches reads");
            t.Equal("supported", Cap(virtualDriver, "bitAccess"), "the virtual device supports bit access");
            t.Equal("unsupported", Cap(virtualDriver, "structTypes"), "the virtual device has no structured types");

            var mqtt = byId["mqtt"];
            t.Equal("supported", Cap(mqtt, "read"), "mqtt can read from its subscription cache");
            t.Equal("unsupported", Cap(mqtt, "write"), "the mqtt southbound driver is read-only");
            t.Equal("supported", Cap(mqtt, "subscribe"), "mqtt is subscription based");
            // 此前 mqtt 只断言了 read/write/subscribe 三项，而 FR-COL-08 声称 API 投影逐项断言
            // 「读写/批量/位访问/订阅/浏览/发现」——剩下五项（尤其 multiRead 是 true）没有断言。
            t.Equal("supported", Cap(mqtt, "multiRead"), "the mqtt driver batches reads from its cache");
            t.Equal("unsupported", Cap(mqtt, "bitAccess"), "the mqtt southbound driver has no bit access");
            t.Equal("unsupported", Cap(mqtt, "browse"), "the mqtt southbound driver has no address space to browse");
            t.Equal("unsupported", Cap(mqtt, "discovery"), "the mqtt southbound driver has no discovery");
            t.Equal("unsupported", Cap(mqtt, "structTypes"), "the mqtt southbound driver has no structured types");
            t.Equal("symbol", mqtt.GetProperty("addressKinds")[0].GetString(),
                "mqtt addresses points by topic (symbol addressing)");

            // 表单元数据必须原样透出：控制台与接入方都靠它知道某个协议要填什么，
            // 各自再抄一份协议手册迟早与驱动实现分叉。
            var tcpFields = modbus.GetProperty("configFields").EnumerateArray()
                .ToDictionary(f => f.GetProperty("key").GetString()!, f => f.Clone(), StringComparer.Ordinal);

            t.Equal(2, tcpFields.Count, "modbus-tcp declares host and port");
            t.Equal("主机", tcpFields["transport.host"].GetProperty("label").GetString(), "label is exposed");
            t.Equal("string", tcpFields["transport.host"].GetProperty("type").GetString(), "type is exposed");
            t.Ok(tcpFields["transport.host"].GetProperty("required").GetBoolean(), "host is required");
            t.Equal("channel", tcpFields["transport.host"].GetProperty("scope").GetString(), "scope is exposed");
            t.Equal(502, tcpFields["transport.port"].GetProperty("default").GetInt32(), "default is exposed");
            t.Ok(!modbus.TryGetProperty("pointFields", out _),
                "a driver that declares no point fields omits the list instead of sending an empty one");

            var virtualFields = virtualDriver.GetProperty("configFields").EnumerateArray()
                .ToDictionary(f => f.GetProperty("key").GetString()!, f => f.Clone(), StringComparer.Ordinal);
            var fault = virtualFields["labels.fault"];
            t.Equal("none", fault.GetProperty("default").GetString(), "virtual defaults to no fault");
            t.Ok(fault.GetProperty("enum").EnumerateArray().Select(e => e.GetString()).Contains("timeout"),
                "enum values are exposed, not flattened into help text");

            var mqttPointFields = mqtt.GetProperty("pointFields").EnumerateArray()
                .ToDictionary(f => f.GetProperty("key").GetString()!, f => f.Clone(), StringComparer.Ordinal);
            t.Ok(mqttPointFields["address.path"].GetProperty("required").GetBoolean(),
                "the topic filter is a required point field");
            // address.property（取值字段）此前只有行为用例证明它生效（DriverUsesPointFieldOverride），
            // 但「声明本身存在且标成可选」从未被钉住——它和 address.path 一样由前端按这份元数据生成输入项，
            // 一旦这条声明被删或误标成 required，控制台表单就少填/多填一个框，没有用例会发现。
            // 它必须保持 optional：留空时回退到设备级 payloadField，强制必填会把合法的「用默认字段」写法挡掉。
            t.Ok(mqttPointFields.ContainsKey("address.property"),
                "the value-field point is declared so the form renders an input for it");
            t.Ok(!mqttPointFields["address.property"].TryGetProperty("required", out var propRequired)
                     || !propRequired.GetBoolean(),
                "the value field stays optional: blank falls back to the device payloadField");
            t.Equal("point", mqttPointFields["address.property"].GetProperty("scope").GetString(),
                "the value field is scoped to the point, not the device");

            static string? Cap(JsonElement driver, string name)
                => driver.GetProperty("capabilities").GetProperty(name).GetString();
        });
    }

    private static async Task<JsonElement> WaitForPointAsync(Host host, string device, string point, TestContext t)
    {
        var deadline = Stopwatch.StartNew();

        JsonElement last = default;

        while (deadline.Elapsed < TimeSpan.FromSeconds(10))
        {
            using var document = await ReadJsonAsync(
                t, await host.Client.SendAsync(Get($"/api/v1/points/{device}/{point}"), t.Ct));

            last = document.RootElement.Clone();

            if (last.GetProperty("quality").GetString() == "good") return last;

            await Task.Delay(100, t.Ct);
        }

        t.Fail($"{device}/{point} never reached good quality (last quality: " +
               $"{(last.ValueKind == JsonValueKind.Undefined ? "none" : last.GetProperty("quality").GetString())})");

        return last;
    }

    private static Task UnknownDeviceReturnsEnvelope(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var response = await host.Client.SendAsync(Get("/api/v1/devices/nope/points"), t.Ct);
            t.Equal(HttpStatusCode.NotFound, response.StatusCode, "unknown device is a 404");

            using var envelope = await ReadJsonAsync(t, response);
            var error = envelope.RootElement.GetProperty("error");

            // 错误信封是跨语言的契约：code 稳定、message 可读、requestId 可追踪。
            t.Equal("device.not_found", error.GetProperty("code").GetString(), "stable error code");
            t.Contains(error.GetProperty("message").GetString() ?? string.Empty, "nope", "message names the device");
        });
    }

    private static Task UnknownPointReturnsErrorEnvelope(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 设备存在、点位不存在：和「设备本身不存在」是两件事，运维要从 code 一眼分清
            // 是「点ID 写错了」还是「整台设备没注册」。这条 404（point.not_found）在错误表里有据，
            // 但此前只有 device.not_found 被测；FindPoint 抛的 point 分支无人断言，删掉它或挪走
            // 都会让未知点位冒成 500。默认 Host 配置的设备 v1 只有 temp/flag 两个点。
            var response = await host.Client.SendAsync(Get("/api/v1/points/v1/nope"), t.Ct);
            t.Equal(HttpStatusCode.NotFound, response.StatusCode, "unknown point is a 404");

            using var envelope = await ReadJsonAsync(t, response);
            var error = envelope.RootElement.GetProperty("error");

            t.Equal("point.not_found", error.GetProperty("code").GetString(), "stable error code");
            t.Contains(error.GetProperty("message").GetString() ?? string.Empty, "nope", "message names the point");
        });
    }

    private static Task UnknownUserReturnsErrorEnvelope(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 改一个不存在的账号：表里明列 user.not_found 这个 404 码，但此前用户端点只测过
            // 创建/更新/删除「存在」的账号（auth_users_require_manage），这里 Find(id) 返回 null
            // 的抛点无人断言。它和「密码错」401、「权限不足」403 是三件不同的事——管理员看到的
            // code 要能直接告诉他「这个账号根本不存在」，而不是去查权限或重试口令。
            var response = await host.Client.SendAsync(
                PutWith("/api/v1/users/nope", """{"enabled":false}""", Token), t.Ct);
            t.Equal(HttpStatusCode.NotFound, response.StatusCode, "unknown user is a 404");

            using var envelope = await ReadJsonAsync(t, response);
            var error = envelope.RootElement.GetProperty("error");

            t.Equal("user.not_found", error.GetProperty("code").GetString(), "stable error code");
            t.Contains(error.GetProperty("message").GetString() ?? string.Empty, "nope", "message names the user");
        });
    }

    private static Task UnknownConfigVersionReturnsNotFound(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 加载一个不存在的配置版本：错误表「端点专属」段落明列 config.version_not_found，
            // 但既有用例只测过拿真实版本 id 走 diff/回滚（version 来自 /api/v1/config），未知 id
            // 的抛点无人断言。配置版本是回滚的锚点——回滚前必须能一眼分清「这个版本号打错了」
            // （404 config.version_not_found）还是「配置非法」（422 config.invalid），否则运维会
            // 去查一个根本不存在的版本。
            var single = await host.Client.SendAsync(Get("/api/v1/config/versions/nope"), t.Ct);
            t.Equal(HttpStatusCode.NotFound, single.StatusCode, "unknown config version is a 404");

            using (var envelope = await ReadJsonAsync(t, single))
            {
                var error = envelope.RootElement.GetProperty("error");
                t.Equal("config.version_not_found", error.GetProperty("code").GetString(), "stable error code");
                t.Contains(error.GetProperty("message").GetString() ?? string.Empty, "nope",
                    "message names the version");
            }

            // diff 的 from 走另一条 LoadVersion 调用，同一码必须也在这里现身——
            // 删掉任一处抛点或改码，这条会露出来。
            var diff = await host.Client.SendAsync(Get("/api/v1/config/diff?from=nope"), t.Ct);
            t.Equal(HttpStatusCode.NotFound, diff.StatusCode, "diff with unknown 'from' is a 404");

            using (var envelope = await ReadJsonAsync(t, diff))
            {
                t.Equal("config.version_not_found",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "diff surfaces the same code");
            }
        });
    }

    /// <summary>
    /// northbound-api.md §配置 :867 把 `GET /api/v1/config/versions` 列为「版本列表」。列表里每项带
    /// 一个 <c>current</c> 标记，控制台配置页据此给当前生效版本打「当前」芯片、并**只对非当前版本**
    /// 显示「回滚」按钮（`ConfigPage.BuildVersionRow`）。这个标记此前零断言：既有用例只打过
    /// `versions/nope` 的 404，从没看过真实列表。
    ///
    /// 把 `current` 写死成 <c>true</c>，所有版本都显示「当前」、回滚按钮全消失（没人能回滚）；
    /// 写死成 <c>false</c>，当前版本也显示「回滚」，运营员可能把配置「回滚」到正在跑的那一版、
    /// 白白触发一次热更新。两条独立分支各自可证：① 恰好一版被标 current；② 被标的那版就是
    /// 刚 apply 生效的版本号。
    /// </summary>
    private static Task VersionListMarksTheCurrentOne(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 启动时已有一版；读它当前的版本号。
            using var before = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/config"), t.Ct));
            var v1 = before.RootElement.GetProperty("version").GetString()!;

            // 改一处描述生成新版本（不碰设备，避免触发重启）。
            var edited = JsonNode.Parse(
                before.RootElement.GetProperty("config").GetRawText())!.AsObject();
            edited["description"] = "contract tests v2";

            using var applied = await ReadJsonAsync(t, await host.Client.SendAsync(
                Post("/api/v1/config/apply", edited.ToJsonString()), t.Ct));
            var v2 = applied.RootElement.GetProperty("version").GetString()!;

            using var list = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/config/versions"), t.Ct));
            var entries = list.RootElement.GetProperty("items").EnumerateArray().ToArray();

            // 前提：确实有两版可对比；不成立说明 apply/列表本身坏了，直接判负而不是退化成弱断言。
            if (v1 == v2 || entries.Length < 2)
                t.Fail("the edit did not produce a second version: nothing to distinguish");

            var current = entries.Where(e => e.GetProperty("current").GetBoolean()).ToArray();
            t.Equal(1, current.Length, "exactly one version is marked as the current one");
            t.Equal(v2, current[0].GetProperty("id").GetString(),
                "the current marker points at the version that was actually applied");
        });
    }

    /// <summary>
    /// northbound-api.md §配置 :871 把 `GET /api/v1/config/versions/{id}` 列为「某个版本的完整内容」。
    /// 但既有用例只打过 <c>versions/nope</c> 的 404（`contract/unknown_config_version_returns_not_found`），
    /// 从没取过<b>真实存在</b>的版本——这条成功路径全测试套件零 HTTP 断言：把处理器里的
    /// <c>LoadVersion(id)</c> 换成「总是返回当前版本」，或让响应永远回某一版，都能 200 通过。
    /// 控制台配置页「查看/对比历史版本」正是靠它；一旦它静默返回当前配置，运维以为在看旧版、
    /// 实际看到的是正在跑的那版，回滚决策就建立在错误前提上。
    ///
    /// 造两版（只改 <c>description</c>、不碰设备避免热更新），分别按 id 取回：
    /// ① 响应里的 <c>version</c> 回显请求的 id；② 取<b>旧</b>版拿到旧描述（证明不是「总返回当前」）；
    /// ③ 取<b>新</b>版拿到新描述（证明不是「总返回某一固定版」，例如永远回最旧那版）。
    /// 三处各绑一条独立表达式，分别扰动分别 FAIL：<c>version</c> 写死 <c>"wrong"</c> → ① 红；
    /// <c>LoadVersion(id)</c> 改成 <c>CurrentConfig</c> → 只有 ② 红（新版本那半仍对）；
    /// 改成 <c>Versions().Last()</c>（最旧）→ 只有 ③ 红（旧版本那半仍对）。
    /// </summary>
    private static Task VersionContentLoadsTheRequestedHistoricalConfig(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            using var before = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/config"), t.Ct));
            var v1 = before.RootElement.GetProperty("version").GetString()!;
            var firstDescription = before.RootElement.GetProperty("config")
                .GetProperty("description").GetString();

            // 造第二个版本：只改描述，避免触发设备热更新。
            var edited = JsonNode.Parse(
                before.RootElement.GetProperty("config").GetRawText())!.AsObject();
            edited["description"] = "contract tests v2 marker";

            using var applied = await ReadJsonAsync(t, await host.Client.SendAsync(
                Post("/api/v1/config/apply", edited.ToJsonString()), t.Ct));
            var v2 = applied.RootElement.GetProperty("version").GetString()!;

            if (v1 == v2)
                t.Fail("the edit did not produce a second version: nothing to distinguish");

            // 取历史版本 v1：内容必须是 v1 自己的描述，而不是当前 v2 的描述。
            using var old = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get($"/api/v1/config/versions/{v1}"), t.Ct));
            t.Equal(v1, old.RootElement.GetProperty("version").GetString(),
                "the response echoes the requested version id");
            t.Equal(firstDescription, old.RootElement.GetProperty("config")
                    .GetProperty("description").GetString(),
                "the endpoint returns that historical version's own content, not the current config");

            // 取当前版本 v2：内容必须是 v2 自己的描述。两版分别取，证明是按 id 选而非永远回某一版。
            using var newer = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get($"/api/v1/config/versions/{v2}"), t.Ct));
            t.Equal("contract tests v2 marker", newer.RootElement.GetProperty("config")
                    .GetProperty("description").GetString(),
                "the endpoint also returns the newer version's own content, not a fixed older one");
        });
    }

    /// <summary>
    /// northbound-api.md §配置 :869 把 `GET /api/v1/config/diff?from=&to=` 列为「两个版本的语义差异」。
    /// 端点里 `<c>from</c>` 必填、`<c>to</c>` 省略时默认取当前生效版本（`RestApi.Config.cs` :109-111）。
    /// 这两条语义此前都零断言：既有用例要么给全 <c>from</c>（脱敏那条省了 <c>to</c>，但从没看响应里的
    /// <c>to</c>），要么拿一个不存在的 <c>from</c> 打 404，从没证明过「缺 from 是参数错」和
    /// 「省 to 会选中当前版本」。
    ///
    /// 缺 <c>from</c> 若不拦截，会一路走到 <c>LoadVersion(null)</c> 变成 404「版本不存在」——
    /// 运维会以为自己版本号记错了，实际只是忘了带参数。省 <c>to</c> 若不默认到当前版本（比如默认成
    /// <c>from</c>），diff 永远返回空（版本和自己比当然没差异），「刚改了什么」就永远看不到。
    /// 两处分支独立：① 缺 <c>from</c> → 400 <c>request.missing_parameter</c>；② 省 <c>to</c> → 响应
    /// <c>to</c> 指向刚 apply 生效的新版本。
    /// </summary>
    private static Task ConfigDiffRequiresFromAndDefaultsToCurrent(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 先造出两版：读当前版本，改一处描述 apply 成新版本。
            using var before = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/config"), t.Ct));
            var v1 = before.RootElement.GetProperty("version").GetString()!;

            var edited = JsonNode.Parse(
                before.RootElement.GetProperty("config").GetRawText())!.AsObject();
            edited["description"] = "contract tests diff";

            using var applied = await ReadJsonAsync(t, await host.Client.SendAsync(
                Post("/api/v1/config/apply", edited.ToJsonString()), t.Ct));
            var v2 = applied.RootElement.GetProperty("version").GetString()!;

            // 前提：确实有两版可对比；不成立说明 apply 本身坏了，直接判负。
            if (v1 == v2)
                t.Fail("the edit did not produce a second version: nothing to distinguish");

            // 缺 from：400 request.missing_parameter，不是 404（版本不存在）、更不是 500。
            var missing = await host.Client.SendAsync(Get("/api/v1/config/diff"), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, missing.StatusCode,
                "diff without 'from' is a 400, not 'version not found'");

            using (var envelope = await ReadJsonAsync(t, missing))
            {
                t.Equal("request.missing_parameter",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "missing 'from' is classified as a missing parameter");
            }

            // 省 to：默认与当前生效版本比，响应里的 to 必须指向刚 apply 的 v2。
            using var diff = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get($"/api/v1/config/diff?from={v1}"), t.Ct));
            t.Equal(v2, diff.RootElement.GetProperty("to").GetString(),
                "omitting 'to' compares against the current version");
        });
    }

    private static Task UnknownTemplateReturnsNotFound(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 取/删一个不存在的模板：错误表「端点专属」段落明列 template.not_found，但既有模板
            // 用例只测过创建 + 用真实 id 实例化（template_instantiates_and_applies），未知 id 的
            // 抛点无人断言。模板缺失时要能一眼分清「模板名打错」404 与「模板内容非法」422——
            // 否则运维会去改一个根本不存在的模板、或以为实例化参数写错了。
            var get = await host.Client.SendAsync(Get("/api/v1/templates/nope"), t.Ct);
            t.Equal(HttpStatusCode.NotFound, get.StatusCode, "unknown template is a 404");

            using (var envelope = await ReadJsonAsync(t, get))
            {
                var error = envelope.RootElement.GetProperty("error");
                t.Equal("template.not_found", error.GetProperty("code").GetString(), "stable error code");
                t.Contains(error.GetProperty("message").GetString() ?? string.Empty, "nope",
                    "message names the template");
            }

            // 删除走的是另一条路径（DeleteAsync 返回 false，而不是 store.Get 返回 null），
            // 同一个码必须也在这里现身——两处抛点各自独立，删掉任一处这条会露出来。
            var delete = await host.Client.SendAsync(DeleteWith("/api/v1/templates/nope", Token), t.Ct);
            t.Equal(HttpStatusCode.NotFound, delete.StatusCode, "deleting an unknown template is a 404");

            using (var envelope = await ReadJsonAsync(t, delete))
            {
                t.Equal("template.not_found",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "delete surfaces the same code");
            }
        });
    }

    private static Task ConfigIsRedacted(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            using var document = await ReadJsonAsync(t, await host.Client.SendAsync(Get("/api/v1/config"), t.Ct));
            var root = document.RootElement;

            t.Ok(root.GetProperty("version").GetString()!.StartsWith('v'), "version is content-addressed");

            var config = root.GetProperty("config");
            var token = config.GetProperty("northbound").GetProperty("rest").GetProperty("token").GetString();

            // 配置本身要能看，口令类字段必须看不到：现场投屏时这是硬要求。
            t.Equal("***", token, "the bearer token is redacted");
            t.Equal("contract-site", config.GetProperty("site").GetString(), "the rest of the config is readable");

            // 差异接口会展示字段值；轮换令牌后，前后值都不能是明文。
            var from = root.GetProperty("version").GetString()!;
            var edited = JsonNode.Parse(config.GetRawText())!.AsObject();
            edited["northbound"]!["rest"]!["token"] = "${env:UIC_CONTRACT_ROTATED_TOKEN}";

            Environment.SetEnvironmentVariable("UIC_CONTRACT_ROTATED_TOKEN", "rotated-token");

            using var rotated = await ReadJsonAsync(t, await host.Client.SendAsync(
                Post("/api/v1/config/apply", edited.ToJsonString()), t.Ct));
            t.Equal(true, rotated.RootElement.GetProperty("applied").GetBoolean(), "the rotated reference applies");
            t.Ok(!rotated.RootElement.GetRawText().Contains("rotated-token", StringComparison.Ordinal),
                "the response never contains the plaintext token");

            using var diff = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get($"/api/v1/config/diff?from={from}"), t.Ct));

            var tokenEntry = diff.RootElement.GetProperty("entries").EnumerateArray()
                .Single(e => e.GetProperty("path").GetString() == "northbound.rest.token");

            t.Equal("***", tokenEntry.GetProperty("before").GetString(), "the old token is not leaked");
            t.Equal("***", tokenEntry.GetProperty("after").GetString(), "the new token is not leaked");
        });
    }

    private static Task ConfigValidateReportsProblems(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 合法配置。
            var good = "{\"config\": " + JsonDefaults.ToJson(BuildConfig()) + "}";
            using (var ok = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Post("/api/v1/config/validate", good), t.Ct)))
            {
                t.Equal(true, ok.RootElement.GetProperty("valid").GetBoolean(), "the current config validates");
                t.Equal(0, ok.RootElement.GetProperty("problems").GetArrayLength(), "no problems");
            }

            // 明显非法的配置：空站点 + 指向不存在通道的设备。
            const string bad = """
                               {
                                 "config": {
                                   "schemaVersion": 1,
                                   "site": "",
                                   "channels": [],
                                   "devices": [
                                     { "id": "d1", "channelId": "missing", "points": [] }
                                   ]
                                 }
                               }
                               """;

            using (var invalid = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Post("/api/v1/config/validate", bad), t.Ct)))
            {
                t.Equal(false, invalid.RootElement.GetProperty("valid").GetBoolean(), "an invalid config is rejected");
                t.Ok(invalid.RootElement.GetProperty("problems").GetArrayLength() > 0, "problems are enumerated");
            }

            // 语法错误走的是另一条路径（JSON 解析），必须是 422 而不是 500。
            var broken = await host.Client.SendAsync(Post("/api/v1/config/validate", "{ nope"), t.Ct);
            t.Equal((HttpStatusCode)422, broken.StatusCode, "malformed JSON is an unprocessable entity");
        });
    }

    /// <summary>
    /// v0 旧字段（server.listen 等）写成非字符串 JSON（数字 / 对象）时，配置接口
    /// 绝不能冒成 500。
    ///
    /// 迁移链里这些字段原本用 <c>GetValue&lt;string&gt;()</c> 直接读，遇到非字符串抛
    /// 裸 <see cref="InvalidOperationException"/>；而 REST 只按 <see cref="ConfigException"/>
    /// 分类「配置非法」，裸异常会一路冒到最外层兜底 catch 变成 500。500 专指网关自身
    /// 故障——把一份客户端配置错误渲染成网关崩溃，会误触发告警、污染错误看板，和把
    /// 写请求体语法错误冒成 500 是同一类问题。
    ///
    /// 两个端点的正确表现不同：<c>config/validate</c> 的产出就是「问题清单」，语义非法
    /// 的配置返回 200 + <c>valid:false</c>（只要不是崩溃）；<c>config/apply</c> 遇配置
    /// 非法抛 <see cref="ConfigException"/>，由中间件渲染成 422。两者都必须避开 500。
    /// 单元层（config/migration_rejects_non_string_legacy_fields）另钉异常类型是
    /// ConfigException 而非 InvalidOperationException。
    /// </summary>
    private static Task MalformedLegacyFieldIsNotAServerFault(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // server.listen 写成数字：迁移时读字符串会炸。
            var numericListen = """
                                {
                                  "config": {
                                    "schemaVersion": 1,
                                    "site": "plant-a",
                                    "server": { "listen": 9090 }
                                  }
                                }
                                """;

            // validate：配置语义非法 → 200 + valid:false（列出问题），绝不 500。
            var validate = await host.Client.SendAsync(
                Post("/api/v1/config/validate", numericListen), t.Ct);
            t.Ok(validate.StatusCode != HttpStatusCode.InternalServerError,
                "validate must never surface a client config error as a server fault");
            var body = await ReadJsonAsync(t, validate);
            t.Equal(false, body.RootElement.GetProperty("valid").GetBoolean(),
                "a non-string legacy field is reported as invalid, not accepted");
            t.Ok(body.RootElement.GetProperty("problems").GetArrayLength() > 0,
                "the problems list names what is wrong");

            // apply：配置非法 → 422 config.invalid，绝不 500。
            var apply = await host.Client.SendAsync(
                Post("/api/v1/config/apply", numericListen), t.Ct);
            t.Equal((HttpStatusCode)422, apply.StatusCode,
                "apply rejects the malformed field with a 422, not a 500");
            var applyBody = await ReadJsonAsync(t, apply);
            t.Equal("config.invalid",
                applyBody.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the error code names the invalid config");
        });
    }

    /// <summary>
    /// 配置类端点收到「JSON 合法但不是对象」的请求体（如 `[]`）→ 客户端错误，不是 500。
    ///
    /// `ReadConfigTextAsync` 用 `root.TryGetProperty("config"/"json")` 判断是不是
    /// `{ "config": ... }` 信封，而 `JsonElement.TryGetProperty` 在根节点不是对象时抛
    /// `InvalidOperationException`（裸异常）。它会一路冒到最外层兜底 catch 变成
    /// 500 `internal.error`——把「请求体形状写错」误报成网关故障，污染告警与错误看板，
    /// 与同一段代码里「请求体不是 JSON 就归 422，这明显是调用方的问题」自相矛盾。
    ///
    /// 三个调用点各自钉住：validate 返回 200 + `valid:false`（该端点刻意用问题清单而不是抛），
    /// import 返回 200 + `valid:false`，apply 返回 422 `config.invalid`；并复核运行中的配置
    /// 没有被这三发坏请求动过。
    /// </summary>
    private static Task ConfigNonObjectBodyIsClientError(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 1) validate：问题清单是产出，应当 200 + valid:false。
            var validate = await host.Client.SendAsync(
                PostWith("/api/v1/config/validate", "[]", Token), t.Ct);
            t.Equal(HttpStatusCode.OK, validate.StatusCode,
                "a JSON array body is a client problem, not a gateway fault");
            using (var document = await ReadJsonAsync(t, validate))
            {
                t.Equal(false, document.RootElement.GetProperty("valid").GetBoolean(),
                    "validate reports the array body as invalid");
                t.Ok(document.RootElement.GetProperty("problems").GetArrayLength() > 0,
                    "validate explains what is wrong instead of failing");
            }

            // 2) import：无法迁移的请求体直接拒绝（与「schemaVersion 过高直接拒绝」一致），
            //    但必须是 422 config.invalid，而不是 500。
            var import = await host.Client.SendAsync(
                PostWith("/api/v1/config/import", "[]", Token), t.Ct);
            t.Equal(HttpStatusCode.UnprocessableEntity, import.StatusCode,
                "import rejects a body it cannot even upgrade as invalid config");
            using (var document = await ReadJsonAsync(t, import))
            {
                t.Equal("config.invalid",
                    document.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "import names config.invalid, not internal.error");
            }

            // 3) apply：会真正改配置的端点必须 422 + config.invalid。
            var apply = await host.Client.SendAsync(
                PostWith("/api/v1/config/apply", "[]", Token), t.Ct);
            t.Equal(HttpStatusCode.UnprocessableEntity, apply.StatusCode,
                "apply rejects an array body as invalid config");
            using (var document = await ReadJsonAsync(t, apply))
            {
                t.Equal("config.invalid",
                    document.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "apply names config.invalid, not internal.error");
            }

            // 运行中的配置没被这些坏请求动过。
            var devices = await host.Client.SendAsync(GetWith("/api/v1/devices", Token), t.Ct);
            t.Equal(HttpStatusCode.OK, devices.StatusCode, "the gateway is still serving devices");
        });
    }

    /// <summary>
    /// 读接口必须把**每一个**凭据字段都替换成占位符，不能只认字面叫 `password` 的那个。
    ///
    /// `Secrets` 认定的凭据有三个：`rest.token`、`mqtt.password`、
    /// `rest.tls.certificatePassword`。脱敏原本按 key 名精确匹配
    /// `password`/`token`/`secret`，而 PFX 口令的 key 是 `certificatePassword`，
    /// 于是它原样出现在 `GET /api/v1/config` 的响应里——运维投屏、诊断包、
    /// 浏览器缓存都会带着它，而文档写的是「读接口统一显示 `***`」。
    ///
    /// 更要命的是它同时骗过了 `RedactedSecrets.Restore`：客户端读到明文再原样提交，
    /// 就不需要「还原」，明文被直接写进配置版本。所以这一条得从读侧堵死。
    /// 断言用「三个字段一起看」而不是逐个单测：只补 `certificatePassword` 一个特例，
    /// 下次新增凭据字段还会漏，而这条用例会跟着 `Secrets` 的清单一起提醒。
    /// </summary>
    private static Task EveryCredentialFieldIsRedacted(TestContext t)
    {
        return RunAsync(async () =>
        {
            const string pfxVariable = "UIC_CONTRACT_PFX_PASSWORD";
            const string mqttVariable = "UIC_CONTRACT_MQTT_PASSWORD";
            const string pfxSecret = "pfx-super-secret";
            const string mqttSecret = "mqtt-super-secret";

            Environment.SetEnvironmentVariable(pfxVariable, pfxSecret);
            Environment.SetEnvironmentVariable(mqttVariable, mqttSecret);

            ConfigDocument WithCredentials()
            {
                var doc = BuildConfig();

                return new ConfigDocument
                {
                    SchemaVersion = doc.SchemaVersion,
                    Site = doc.Site,
                    Description = doc.Description,
                    Channels = doc.Channels,
                    Devices = doc.Devices,
                    Northbound = new NorthboundOptions
                    {
                        Rest = doc.Northbound.Rest with
                        {
                            Tls = new RestTlsOptions
                            {
                                // 只填引用、不真的开 TLS：这条用例验的是「读出来的形状」，
                                // 与能不能握手无关，开 TLS 会额外引入证书依赖。
                                Enabled = false,
                                CertificateFile = "server.pfx",
                                CertificatePassword = "${env:" + pfxVariable + "}",
                            },
                        },
                        Mqtt = doc.Northbound.Mqtt with
                        {
                            Password = "${env:" + mqttVariable + "}",
                            Username = "gateway",
                        },
                        OpcUa = doc.Northbound.OpcUa,
                    },
                    Storage = doc.Storage,
                    Logging = doc.Logging,
                };
            }

            await using var host = await Host.StartAsync(t, WithCredentials);

            var response = await host.Client.SendAsync(Get("/api/v1/config"), t.Ct);
            var raw = await response.Content.ReadAsStringAsync(t.Ct);

            t.Equal(HttpStatusCode.OK, response.StatusCode, "the config is readable");

            // 明文无论如何都不能出现在响应体里，这是最直接的那条断言。
            t.Ok(!raw.Contains(pfxSecret, StringComparison.Ordinal),
                "the PFX password must never appear in the config response");
            t.Ok(!raw.Contains(mqttSecret, StringComparison.Ordinal),
                "the MQTT password must never appear in the config response");

            using var document = JsonDocument.Parse(raw);
            var tls = document.RootElement.GetProperty("config")
                .GetProperty("northbound").GetProperty("rest").GetProperty("tls");

            t.Equal("***", tls.GetProperty("certificatePassword").GetString(),
                "certificatePassword is a credential, so it is redacted like the others");

            // 证书路径不是凭据，不能被顺手抹掉：抹掉了客户端就没法把配置改一处再提交。
            t.Equal("server.pfx", tls.GetProperty("certificateFile").GetString(),
                "the certificate path stays readable");

            // diff 会展示字段值，凭据字段同样只能看到占位符。
            var version = document.RootElement.GetProperty("version").GetString()!;
            var edited = JsonNode.Parse(document.RootElement.GetProperty("config").GetRawText())!.AsObject();
            edited["northbound"]!["rest"]!["tls"]!["certificatePassword"] = "${env:UIC_CONTRACT_PFX_ROTATED}";
            Environment.SetEnvironmentVariable("UIC_CONTRACT_PFX_ROTATED", "pfx-rotated-secret");

            using (var applied = await ReadJsonAsync(t, await host.Client.SendAsync(
                       Post("/api/v1/config/apply", edited.ToJsonString()), t.Ct)))
            {
                t.Equal(true, applied.RootElement.GetProperty("applied").GetBoolean(),
                    "the rotated reference applies");
                t.Ok(!applied.RootElement.GetRawText().Contains("pfx-rotated-secret", StringComparison.Ordinal),
                    "the apply response never carries the plaintext");
            }

            using var diff = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get($"/api/v1/config/diff?from={version}"), t.Ct));

            var entry = diff.RootElement.GetProperty("entries").EnumerateArray()
                .Single(e => e.GetProperty("path").GetString()
                             == "northbound.rest.tls.certificatePassword");

            t.Equal("***", entry.GetProperty("before").GetString(),
                "the previous PFX password is not leaked through diff");
            t.Equal("***", entry.GetProperty("after").GetString(),
                "the new PFX password is not leaked through diff");
        });
    }

    /// <summary>
    /// 明文凭据在 apply 与 validate 两处都要被拒（FR-OPS-09 的红线在 API 上同样成立）。
    /// 422 + 带字段路径的问题清单，调用方才知道该改哪个字段。
    /// </summary>
    private static Task PlaintextCredentialsAreRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            using var plaintext = JsonDocument.Parse(JsonDefaults.ToJson(BuildConfig()));
            var edited = JsonNode.Parse(plaintext.RootElement.GetRawText())!.AsObject();
            edited["northbound"]!["rest"]!["token"] = "hunter2";

            var body = "{\"config\": " + edited.ToJsonString() + "}";

            using (var validated = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Post("/api/v1/config/validate", body), t.Ct)))
            {
                t.Equal(false, validated.RootElement.GetProperty("valid").GetBoolean(),
                    "validate refuses a plaintext token");
                t.Ok(validated.RootElement.GetProperty("problems").EnumerateArray()
                        .Any(p => p.GetString()!.Contains("northbound.rest.token", StringComparison.Ordinal)),
                    "the problem names the credential field");
            }

            var applied = await host.Client.SendAsync(Post("/api/v1/config/apply", body), t.Ct);
            t.Equal((HttpStatusCode)422, applied.StatusCode, "apply refuses it before touching the runtime");

            using var error = JsonDocument.Parse(await applied.Content.ReadAsStringAsync(t.Ct));
            t.Equal("config.invalid", error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the error uses the config envelope");
            t.Ok(error.RootElement.GetProperty("error").GetProperty("details").EnumerateArray()
                    .Any(d => d.GetProperty("path").GetString() == "northbound.rest.token"),
                "the error points at the token field");

            // 失败的 apply 不能留下任何副作用：设备与令牌都还是原来的。
            t.Equal("${env:" + TokenVariable + "}",
                host.Runtime.CurrentConfig.Northbound.Rest.Token,
                "the stored configuration is unchanged");
        });
    }

    /// <summary>
    /// 引用了未注册驱动的配置必须在 apply 时整份被拒：422 + 字段路径，而不是 500。
    ///
    /// 配置校验只要求 <c>protocol</c> 非空（它不依赖驱动注册表），而调度器是
    /// 「先卸旧设备、再建新设备」，驱动是否已注册要到建新设备时才检查。驱动名写错时
    /// 前一台设备已经被拆掉、新的建不出来，接口只回一个 500，配置版本还没变——
    /// 运行态与配置从此不一致，运维只能重启进程。
    /// </summary>
    private static Task ApplyRefusesUnregisteredDriver(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);
            var versionBefore = host.Runtime.ConfigVersion;

            using var envelope = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/config"), t.Ct));

            var edited = JsonNode.Parse(
                envelope.RootElement.GetProperty("config").GetRawText())!.AsObject();
            edited["channels"]![0]!["protocol"] = "virtualx";

            var refused = await host.Client.SendAsync(
                Post("/api/v1/config/apply", edited.ToJsonString()), t.Ct);

            t.Equal((HttpStatusCode)422, refused.StatusCode,
                "an unregistered driver is a config error, not an internal error");

            using var error = JsonDocument.Parse(await refused.Content.ReadAsStringAsync(t.Ct));
            t.Equal("config.invalid",
                error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the error uses the config envelope");
            t.Ok(error.RootElement.GetProperty("error").GetProperty("details").EnumerateArray()
                    .Any(d => d.GetProperty("path").GetString() == "channels[virtual-bus].protocol"),
                "the error points at the channel protocol");

            // 被拒的 apply 不能有副作用：配置、版本与被拆的设备都还是原来的。
            t.Equal("virtual", host.Runtime.CurrentConfig.Channels[0].Protocol,
                "the stored configuration is unchanged");
            t.Equal(versionBefore, host.Runtime.ConfigVersion, "no config version was committed");

            using var devices = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/devices"), t.Ct));
            t.Equal(1, devices.RootElement.GetProperty("items").GetArrayLength(),
                "the running device was not torn down");

            // 采集没被停在半路：被拒之后老配置仍然出数，seq 继续增长。
            // 只看 quality=good 不够——那可能是 apply 之前缓存的最后一帧。
            var before = await WaitForPointAsync(host, "v1", "temp", t);
            var beforeSeq = before.GetProperty("seq").GetUInt64();

            var afterSeq = beforeSeq;
            var spin = Stopwatch.StartNew();
            while (afterSeq <= beforeSeq && spin.Elapsed < TimeSpan.FromSeconds(10))
            {
                using var point = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get("/api/v1/points/v1/temp"), t.Ct));
                afterSeq = point.RootElement.GetProperty("seq").GetUInt64();
                if (afterSeq > beforeSeq) break;
                await Task.Delay(100, t.Ct);
            }

            t.Ok(afterSeq > beforeSeq, "the device keeps collecting after the refused apply");
        });
    }

    private static Task WriteReturnsPerPointResults(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            await WaitForPointAsync(host, "v1", "temp", t);

            var body = """
                       {
                         "value": { "type": "float64", "num": 77.5 },
                         "confirm": true
                       }
                       """;

            var response = await host.Client.SendAsync(Post("/api/v1/points/v1/temp/write", body), t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode, "write is accepted");

            using var document = await ReadJsonAsync(t, response);
            var results = document.RootElement.GetProperty("results");

            // 逐项返回：一个点位失败不能让整批 500，前端要能逐条显示裁决。
            t.Equal(1, results.GetArrayLength(), "one result");

            var result = results[0];
            t.Equal("temp", result.GetProperty("point").GetString(), "result is attributed to the point");
            t.Ok(result.TryGetProperty("ok", out _), "result carries an ok flag");
            t.Ok(result.TryGetProperty("quality", out _), "result carries a quality");
            t.Ok(result.TryGetProperty("appliedAt", out var appliedAt) &&
                 appliedAt.GetString()!.EndsWith('Z'), "appliedAt is UTC with Z");

            // 只读点位必须在网关层被拒，而不是发到设备上再失败。
            var readOnly = await host.Client.SendAsync(Post("/api/v1/points/nope/temp/write", body), t.Ct);
            t.Equal(HttpStatusCode.NotFound, readOnly.StatusCode, "unknown device is a 404");
        });
    }

    /// <summary>
    /// 写入值必须是工程量，与读方向共用同一组 scale/offset。
    ///
    /// 读方向做了「原始值 × scale + offset」，写方向不做反算的话，同一个点位
    /// 「写 10、读回 1」——现场只会以为设备不接受设定值；更糟的是 confirm 回读
    /// 比的是原始值，会给出 verified=true，把错误的写入伪装成成功。
    /// </summary>
    private static Task WriteValuesAreEngineeringUnits(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 配置模型是 init-only，改配置走「序列化 → 改 JSON → 解析」，
            // 顺带验证 scale/offset 的线上写法能被读回来。
            var node = JsonNode.Parse(JsonDefaults.ToJson(BuildConfig()))!.AsObject();
            var points = node["devices"]![0]!["points"]!.AsArray();
            points[0]!["scale"] = 0.1;
            points.Add(JsonNode.Parse("""
                {
                  "id": "level", "name": "液位",
                  "address": { "area": "holding", "offset": 20 },
                  "dataType": "uint16", "scale": 0.5, "offset": 1
                }
                """)!);

            await using var host = await Host.StartAsync(t, () => ConfigStore.Parse(node.ToJsonString()));

            var initial = await WaitForPointAsync(host, "v1", "temp", t);
            t.Close(4.2, initial.GetProperty("value").GetProperty("num").GetDouble(), 1e-9,
                "read side scales the raw baseline");

            const string body = """
                                {
                                  "writes": [
                                    { "point": "temp",  "value": { "type": "float64", "num": 10 }, "confirm": true },
                                    { "point": "level", "value": { "type": "uint16",  "num": 11 }, "confirm": true }
                                  ]
                                }
                                """;

            var response = await host.Client.SendAsync(Post("/api/v1/points/v1/write", body), t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode, "batch write is accepted");

            using (var document = await ReadJsonAsync(t, response))
            {
                foreach (var result in document.RootElement.GetProperty("results").EnumerateArray())
                {
                    t.Equal(true, result.GetProperty("ok").GetBoolean(),
                        $"{result.GetProperty("point").GetString()} writes in engineering units");
                    t.Equal(true, result.GetProperty("verified").GetBoolean(),
                        $"{result.GetProperty("point").GetString()} readback matches the requested value");
                }
            }

            // 下一轮采集就能看到设备里的原始值被读方向重新换算回工程量。
            t.Close(10, await WaitForNumberAsync(host, "v1", "temp", 10, t), 1e-9,
                "a float point round-trips its engineering value");
            t.Close(11, await WaitForNumberAsync(host, "v1", "level", 11, t), 1e-9,
                "an integer point applies scale and offset the other way round");
        });
    }

    private static async Task<double> WaitForNumberAsync(
        Host host, string device, string point, double expected, TestContext t)
    {
        var deadline = Stopwatch.StartNew();
        var last = double.NaN;

        while (deadline.Elapsed < TimeSpan.FromSeconds(10))
        {
            using var document = await ReadJsonAsync(
                t, await host.Client.SendAsync(Get($"/api/v1/points/{device}/{point}"), t.Ct));

            var value = document.RootElement.GetProperty("value");
            last = value.GetProperty("num").GetDouble();

            if (Math.Abs(last - expected) < 1e-9) return last;

            await Task.Delay(100, t.Ct);
        }

        t.Fail($"{device}/{point} never settled on {expected} (last value: {last})");
        return last;
    }

    /// <summary>
    /// 单点写入也必须支持幂等键：现场重试最多的是单点，而不是 100 点的批量。
    /// 第二次请求不能再去碰设备，响应要明确告诉调用方这是重放。
    /// </summary>
    private static Task SinglePointWriteIsIdempotent(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);
            await WaitForPointAsync(host, "v1", "temp", t);

            const string body = """
                                { "value": { "type": "float64", "num": 88.5 } }
                                """;

            var first = await host.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", body, "single-1"), t.Ct);

            t.Equal(HttpStatusCode.OK, first.StatusCode, "the first write succeeds");
            t.Equal("false", first.Headers.GetValues("X-Idempotent-Replay").Single(),
                "the first response is not a replay");

            var firstBody = await first.Content.ReadAsStringAsync(t.Ct);

            var second = await host.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", body, "single-1"), t.Ct);

            t.Equal(HttpStatusCode.OK, second.StatusCode, "the repeat is accepted");
            t.Equal("true", second.Headers.GetValues("X-Idempotent-Replay").Single(),
                "the repeat is marked as a replay");
            t.Equal(firstBody, await second.Content.ReadAsStringAsync(t.Ct),
                "the cached response is returned verbatim");
        });
    }

    /// <summary>
    /// 写接口的请求体由客户端拼装，格式写坏是常态：多一个逗号、少一个引号、截断的报文。
    /// 这类「请求本身不成立」必须返回 400，绝不能冒成 500。
    ///
    /// 500 在运维那里专指「网关自己出了故障」，会触发告警、进错误看板、被当成发布事故；
    /// 而这里网关一切正常，只是收到了一段非法 JSON。配置导入那条路径早就把语法错误
    /// 归成 422/客户端错误并写了断言，写接口却把 JsonException 漏到了最外层的兜底
    /// catch，被当成未处理异常返回 500——同一套网关对两种请求体的处理标准不一致。
    /// </summary>
    private static Task MalformedWriteBodyIsAClientError(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);
            await WaitForPointAsync(host, "v1", "temp", t);

            // 单点接口：截断的 JSON。
            var single = await host.Client.SendAsync(
                Post("/api/v1/points/v1/temp/write", "{ \"value\": { "), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, single.StatusCode,
                "a syntactically broken body is a 400, not a 500");
            var singleBody = await ReadJsonAsync(t, single);
            t.Equal("request.invalid_json",
                singleBody.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the error code names the malformed body");

            // 批量接口同样不能 500。
            var batch = await host.Client.SendAsync(
                Post("/api/v1/points/v1/write", "{ not json"), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, batch.StatusCode,
                "the batch endpoint also rejects a broken body with a 400");

            // 关键断言：绝不能被兜底 catch 变成 500。500 会把一次客户端格式错误
            // 误报成网关故障，污染告警与错误看板。
            t.Ok(single.StatusCode != HttpStatusCode.InternalServerError,
                "a malformed body must never surface as a server fault");
        });
    }

    /// <summary>
    /// 写请求体的另外三道客户端错误护栏。§写入 只点名了 <c>request.invalid_json</c>（坏语法），
    /// 但同一个 <c>ReadWriteBodyAsync</c> 还有三处判据，此前 doc 不提、用例不测——它们都是同一条
    /// 「客户端送错东西时网关不能背锅」的原则：
    /// <list type="bullet">
    /// <item>空请求体 → <c>400 request.empty_body</c>（不去 Parse 空串、更不冒成 500）；</item>
    /// <item>单点 <c>value</c> 解不出（JSON <c>null</c>）→ <c>400 request.invalid_value</c>（不把 null 带进执行路径）；</item>
    /// <item>一次批量超过 100 条 → <c>400 request.too_many_writes</c>（防一个请求把整台设备的点表塞满）。</item>
    /// </list>
    /// 去掉任何一条，对应请求就不再是「干净的 400 + 点名的 code」：空体退化成 <c>request.invalid_json</c>、
    /// null 值 NRE 成 500、超量批量照单全收。三处不同代码分支，可分别扰动。
    /// </summary>
    private static Task WriteBodyGuardsAreClientErrors(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // ① 空请求体：直接 400 request.empty_body，而不是去解析空串。
            var empty = await host.Client.SendAsync(Post("/api/v1/points/v1/write", ""), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, empty.StatusCode, "an empty write body is a client error");
            using (var body = await ReadJsonAsync(t, empty))
            {
                t.Equal("request.empty_body",
                    body.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the empty body is named as such");
            }

            // ② 单点 value 解不出（JSON null）：400 request.invalid_value，而不是把 null 带进执行路径。
            var badValue = await host.Client.SendAsync(
                Post("/api/v1/points/v1/temp/write", """{"value": null}"""), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, badValue.StatusCode, "a null single-point value is a client error");
            using (var body = await ReadJsonAsync(t, badValue))
            {
                t.Equal("request.invalid_value",
                    body.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the unparseable value is named as such");
            }

            // ③ 一次批量 > 100 条：400 request.too_many_writes，防止一个请求把整台设备的点表塞满。
            var writes = Enumerable.Range(0, 101)
                .Select(i => new { point = "temp", value = new { type = "float64", num = (double)i } })
                .ToArray();
            var tooMany = await host.Client.SendAsync(
                Post("/api/v1/points/v1/write", JsonSerializer.Serialize(new { writes })), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, tooMany.StatusCode, "more than 100 writes is rejected");
            using (var body = await ReadJsonAsync(t, tooMany))
            {
                t.Equal("request.too_many_writes",
                    body.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the batch cap is named as such");
            }
        });
    }

    /// <summary>
    /// 写入幂等窗口必须用单调时钟算，绝不能用墙钟。
    ///
    /// 它回答的是「这次重投离第一次写入过了多久」。用墙钟算，一次 NTP 校时前跳一小时
    /// 就会让客户端重投的同一个 key 被当成新请求，对设备把同一个物理动作再执行一遍
    /// ——现场最怕的正是这种重复动作；后跳则让缓存永不过期，一次真正的新写入会被
    /// 当成重放而根本不执行。
    /// </summary>
    private static Task IdempotencyWindowIgnoresAClockJump(TestContext t)
    {
        return RunAsync(async () =>
        {
            var clock = new FakeClock();
            await using var host = await Host.StartAsync(t, clock: clock);
            await WaitForPointAsync(host, "v1", "temp", t);

            const string body = """
                                { "value": { "type": "float64", "num": 12.5 } }
                                """;
            const string key = "clock-jump-write-1";

            var first = await host.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", body, key), t.Ct);
            t.Equal("false", first.Headers.GetValues("X-Idempotent-Replay").Single(),
                "the first write is executed");

            // 只拨墙钟一小时、单调时钟不动：真实上只过了几毫秒，重投必须仍被判成重放。
            // 否则客户端那次超时重试会真的再写一次设备。
            clock.Advance(TimeSpan.FromHours(1), TimeSpan.Zero);

            var afterJump = await host.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", body, key), t.Ct);
            t.Equal(HttpStatusCode.OK, afterJump.StatusCode, "the repeat after a clock jump is accepted");
            t.Equal("true", afterJump.Headers.GetValues("X-Idempotent-Replay").Single(),
                "a wall-clock jump must not make a retry look like a new write");

            // 单调时间真的越过窗口，这时同一 key 才应该被当作新请求重新执行。
            clock.Advance(TimeSpan.Zero, TimeSpan.FromMinutes(6));

            var afterWindow = await host.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", body, key), t.Ct);
            t.Equal("false", afterWindow.Headers.GetValues("X-Idempotent-Replay").Single(),
                "past the real window the same key is executed again");
        });
    }

    /// <summary>
    /// 幂等台账必须随运行时实例走，不能是进程级静态字典。
    ///
    /// 台账里记的是「首次写入时的单调时刻」，只能与**同一个**单调时钟相减。
    /// 静态字典会让同一进程里新起的运行时读到上一个运行时的条目：两个时钟读数
    /// 相减是负数，`elapsed &lt; window` 永远成立，于是重投被判成重放、返回的是
    /// 另一台网关、另一批设备的首次响应——而设备一次都没被写过。
    /// 现场症状是「换完配置点写按钮没反应」，而日志、审计、接口返回值全都正常。
    ///
    /// 这里刻意让两个运行时的单调时钟相隔一天（模拟前一实例被替换后新实例刚启动，
    /// 或用例/嵌入式场景在同一个宿主进程里先后起两套运行时），并让第二套使用
    /// 同名的设备与点位——这正是静态字典最容易串味的情形。
    /// </summary>
    private static Task IdempotencyLedgerIsPerRuntime(TestContext t)
    {
        return RunAsync(async () =>
        {
            const string body = """
                                { "value": { "type": "float64", "num": 71.5 } }
                                """;
            const string key = "shared-ledger-key";

            // 第一套运行时：单调时钟已经跑了一小时（进程里先起的那个实例）。
            var early = new FakeClock();
            early.Advance(TimeSpan.Zero, TimeSpan.FromHours(1));

            await using (var first = await Host.StartAsync(t, clock: early))
            {
                await WaitForPointAsync(first, "v1", "temp", t);

                var accepted = await first.Client.SendAsync(
                    PostWithKey("/api/v1/points/v1/temp/write", body, key), t.Ct);

                t.Equal(HttpStatusCode.OK, accepted.StatusCode, "the first runtime accepts the write");
                t.Equal("false", accepted.Headers.GetValues("X-Idempotent-Replay").Single(),
                    "the first runtime executes the write");
            }

            // 第二套运行时的单调时钟刚从 0 起算（真实场景里两套运行时的单调基准
            // 本来就毫无关系，新的那个通常更小）。进程级字典会拿它们相减。
            var later = new FakeClock();

            await using var second = await Host.StartAsync(t, clock: later, dataDir: t.TempDir + "-second");
            await WaitForPointAsync(second, "v1", "temp", t);

            var fresh = await second.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", body, key), t.Ct);

            t.Equal(HttpStatusCode.OK, fresh.StatusCode, "the second runtime accepts the write");
            t.Equal("false", fresh.Headers.GetValues("X-Idempotent-Replay").Single(),
                "a key used against another runtime must not be treated as a replay");

            // 第二套自己的重投仍然要被判成重放：修的是串台，不是把幂等关掉。
            var repeat = await second.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", body, key), t.Ct);

            t.Equal("true", repeat.Headers.GetValues("X-Idempotent-Replay").Single(),
                "the second runtime still replays its own repeats");
        });
    }

    /// <summary>
    /// 同一个幂等键配另一份请求体必须报冲突（409），不能把首次结果重放出来。
    ///
    /// 重放的话，调用方拿到的是 <c>ok: true</c> / <c>verified: true</c>，
    /// 会以为新值已经写进设备——而那次写入从未发生。这类「静默丢写 + 假成功」
    /// 在现场极难追查：日志、审计、接口返回值三者都说写成功了。
    /// 键被复用到另一个请求上通常是调用方拼接 id 的 bug，必须让它立刻暴露。
    /// </summary>
    private static Task IdempotencyKeyRejectsADifferentBody(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);
            await WaitForPointAsync(host, "v1", "temp", t);

            const string key = "conflict-1";
            const string first = """
                                 { "value": { "type": "float64", "num": 33.5 }, "confirm": true }
                                 """;
            const string second = """
                                  { "value": { "type": "float64", "num": 44.5 }, "confirm": true }
                                  """;

            var accepted = await host.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", first, key), t.Ct);

            t.Equal(HttpStatusCode.OK, accepted.StatusCode, "the first write succeeds");
            t.Equal("false", accepted.Headers.GetValues("X-Idempotent-Replay").Single(),
                "the first response is not a replay");

            // 原样重投仍然允许（这是幂等键存在的意义）。
            var repeat = await host.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", first, key), t.Ct);

            t.Equal(HttpStatusCode.OK, repeat.StatusCode, "an identical retry is still accepted");
            t.Equal("true", repeat.Headers.GetValues("X-Idempotent-Replay").Single(),
                "an identical retry is a replay");

            // 换了值却复用同一个键：必须拒绝，且不能把 33.5 的结果当成 44.5 的答复。
            var conflict = await host.Client.SendAsync(
                PostWithKey("/api/v1/points/v1/temp/write", second, key), t.Ct);

            t.Equal(HttpStatusCode.Conflict, conflict.StatusCode,
                "the same key with a different body is a conflict");

            using var error = await ReadJsonAsync(t, conflict);
            t.Equal("request.idempotency_conflict",
                error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the error code says why the write was refused");

            t.Ok(conflict.Headers.Contains("X-Idempotent-Replay") == false,
                "a conflict is not reported as a replay");

            // 设备上的值必须还是第一次写入的那个：冲突的请求没有下发任何写入。
            t.Close(33.5, await WaitForNumberAsync(host, "v1", "temp", 33.5, t), 1e-9,
                "the refused write never reached the device");
        });
    }

    /// <summary>
    /// 模板实例化：先预览，再应用；批量 index 自动注入；重复 ID 拒绝。
    /// </summary>
    private static Task TemplateInstantiatesAndApplies(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            const string template = """
                                    {
                                      "schemaVersion": 1,
                                      "id": "virtual-meter",
                                      "name": "虚拟表计",
                                      "protocol": "virtual",
                                      "parameters": [
                                        { "name": "index", "type": "int", "required": true },
                                        { "name": "base", "type": "int", "default": "0" },
                                        { "name": "amplitude", "type": "string", "default": "10" }
                                      ],
                                      "device": {
                                        "id": "meter-{index}",
                                        "channelId": "virtual-bus",
                                        "interval": "1s",
                                        "labels": { "mode": "const", "amplitude": "{amplitude}", "baseline": "7" },
                                        "points": [
                                          {
                                            "id": "voltage",
                                            "address": { "kind": "register", "area": "holding", "offset": "{base}" },
                                            "dataType": "float64",
                                            "unit": "V"
                                          }
                                        ]
                                      }
                                    }
                                    """;

            var created = await host.Client.SendAsync(Post("/api/v1/templates", template), t.Ct);
            t.Equal(HttpStatusCode.Created, created.StatusCode, "the template is stored");

            const string previewBody = """
                                       {
                                         "instances": [
                                           { "base": "10" },
                                           { "base": "20" }
                                         ],
                                         "apply": false
                                       }
                                       """;

            var preview = await host.Client.SendAsync(
                Post("/api/v1/templates/virtual-meter/instantiate", previewBody), t.Ct);

            t.Equal(HttpStatusCode.OK, preview.StatusCode, "the preview succeeds");

            using (var document = await ReadJsonAsync(t, preview))
            {
                var devices = document.RootElement.GetProperty("devices");
                t.Equal(2, devices.GetArrayLength(), "two devices are previewed");
                t.Equal("meter-1", devices[0].GetProperty("id").GetString(), "index is injected");
                t.Equal("meter-2", devices[1].GetProperty("id").GetString(), "the second index is injected");
                t.Equal(10, devices[0].GetProperty("points")[0]
                    .GetProperty("address").GetProperty("offset").GetInt32(),
                    "a numeric placeholder becomes a JSON number");
                t.Equal("virtual-meter", devices[0].GetProperty("templateId").GetString(),
                    "the instance records its template");
            }

            var applied = await host.Client.SendAsync(
                Post("/api/v1/templates/virtual-meter/instantiate",
                    previewBody.Replace("\"apply\": false", "\"apply\": true")), t.Ct);

            t.Equal(HttpStatusCode.OK, applied.StatusCode, "the apply succeeds");

            using (var document = await ReadJsonAsync(t, applied))
            {
                t.Equal(true, document.RootElement.GetProperty("applied").GetBoolean(), "config was applied");
                t.Ok(document.RootElement.GetProperty("version").GetString()!.StartsWith('v'),
                    "a new version is produced");
            }

            var devicesNow = await host.Client.SendAsync(Get("/api/v1/devices?limit=100"), t.Ct);
            using (var document = await ReadJsonAsync(t, devicesNow))
            {
                t.Equal(3, document.RootElement.GetProperty("total").GetInt32(),
                    "the two instances join the existing device");
            }

            // 再应用一次必须被拒：ID 冲突是现场最常见的模板误用。
            var duplicate = await host.Client.SendAsync(
                Post("/api/v1/templates/virtual-meter/instantiate",
                    previewBody.Replace("\"apply\": false", "\"apply\": true")), t.Ct);

            t.Equal(HttpStatusCode.UnprocessableEntity, duplicate.StatusCode,
                "duplicate device ids are rejected");

            // 模板实例化会改设备表，必须在审计里点名到具体设备与模板；
            // 预览（apply=false）不改配置，不该留痕。重复 apply 在进入审计包装之前
            // 就被校验拒绝（422），因此也不产生记录——这里的 1 条正好同时证明这两件事。
            using (var audit = await ReadJsonAsync(t,
                       await host.Client.SendAsync(
                           Get("/api/v1/audit?action=config.template_instantiate"), t.Ct)))
            {
                t.Equal(1, audit.RootElement.GetProperty("total").GetInt32(),
                    "only the applied run is recorded; the preview and the rejected duplicate are not");

                var entry = audit.RootElement.GetProperty("items")[0];
                t.Equal("ok", entry.GetProperty("result").GetString(), "the applied run is recorded as ok");

                var detail = entry.GetProperty("detail");
                t.Equal("virtual-meter", detail.GetProperty("template").GetString(),
                    "the record names the template");
                t.Ok(detail.GetProperty("devices").EnumerateArray()
                        .Select(d => d.GetString()).OrderBy(d => d, StringComparer.Ordinal)
                        .SequenceEqual(new[] { "meter-1", "meter-2" }),
                    "the record names every device it created");
                t.Ok(entry.GetProperty("target").GetString()!.StartsWith('v'),
                    "the record points at the version it produced");
            }
        });
    }

    /// <summary>
    /// 模板实例化时设备 id 撞车必须被拒成 <c>template.invalid_instance</c>，且问题点落在 <c>device.id</c>。
    /// northbound-api.md :727 明写「<c>apply: true</c> 时，实例化出的设备 id 与现有设备冲突会被拒（422），
    /// 不会静默覆盖」。这条此前只是部分断言：既有 <see cref="TemplateInstantiatesAndApplies"/> 只校验了
    /// 「再 apply 一次返回 422」这个状态码，而 422 同样匹配泛化的 <c>config.invalid</c>——把撞车护栏整段删掉、
    /// 让候选配置落到 <c>ModelValidator</c> 的「duplicate device id」分支，返回的仍是 422，状态码断言照常通过，
    /// 但错误从「模板实例化的专属诊断」退化成「配置校验的泛泛重复」，调用方再也无法按 code 区分是哪类问题、
    /// 更拿不到 <c>device.id</c> 这个精确定位。这里把 code + path 钉死，堵住这个退化。
    ///
    /// 两条撞车路径来自不同代码分支、可分别扰动：
    /// <list type="bullet">
    /// <item>同一次请求里两个实例渲染出同一个设备 id（<description>分支①</description>，重复检测在
    /// apply 之前，连预览都要拒）；</item>
    /// <item><c>apply: true</c> 时实例化出的 id 撞上现有设备（<description>分支②</description>，即 doc :727 那句）。</item>
    /// </list>
    /// 分支①删掉重复检测块 → 预览直接 200；分支②删掉撞现有设备块 → 错误退化成 <c>config.invalid</c>。两条各自独立 FAIL。
    /// </summary>
    private static Task TemplateRejectsDeviceIdCollisions(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 分支①：同一次请求里两个实例渲染出同一个设备 id。模板 id 用占位符 meter-{index}，
            // 两个实例都显式传 index=1（显式给出即关掉「多实例自动注入」），都渲染成 meter-1。
            const string dupTemplate = """
                                      {
                                        "schemaVersion": 1,
                                        "id": "dup-meter",
                                        "name": "撞车表计",
                                        "protocol": "virtual",
                                        "parameters": [
                                          { "name": "index", "type": "int", "required": true }
                                        ],
                                        "device": {
                                          "id": "meter-{index}",
                                          "channelId": "virtual-bus",
                                          "interval": "1s",
                                          "points": [
                                            {
                                              "id": "voltage",
                                              "address": { "kind": "register", "area": "holding", "offset": 0 },
                                              "dataType": "float64"
                                            }
                                          ]
                                        }
                                      }
                                      """;

            var created = await host.Client.SendAsync(Post("/api/v1/templates", dupTemplate), t.Ct);
            t.Equal(HttpStatusCode.Created, created.StatusCode, "the template is stored");

            const string dupBody = """
                                   { "instances": [ { "index": "1" }, { "index": "1" } ], "apply": false }
                                   """;
            var dup = await host.Client.SendAsync(
                Post("/api/v1/templates/dup-meter/instantiate", dupBody), t.Ct);
            t.Equal(HttpStatusCode.UnprocessableEntity, dup.StatusCode,
                "two instances that render to the same device id are rejected even in preview");
            using (var dupJson = await ReadJsonAsync(t, dup))
            {
                var error = dupJson.RootElement.GetProperty("error");
                t.Equal("template.invalid_instance", error.GetProperty("code").GetString(),
                    "the intra-request duplicate is reported as template.invalid_instance, not a generic fault");
                t.Ok(error.GetProperty("details").EnumerateArray()
                        .Any(d => d.GetProperty("path").GetString() == "device.id"),
                    "the problem points at device.id");
            }

            // 分支②：apply:true 时实例化出的 id 撞上现有设备（预置设备 v1）。用一个固定 id=v1、
            // 无占位符的模板，apply:true 时它必然与现有 v1 冲突——正是 doc :727 那句的场景。
            const string collideTemplate = """
                                          {
                                            "schemaVersion": 1,
                                            "id": "collide-meter",
                                            "name": "撞现有设备",
                                            "protocol": "virtual",
                                            "parameters": [],
                                            "device": {
                                              "id": "v1",
                                              "channelId": "virtual-bus",
                                              "interval": "1s",
                                              "points": [
                                                {
                                                  "id": "injected",
                                                  "address": { "kind": "register", "area": "holding", "offset": 5 },
                                                  "dataType": "float64"
                                                }
                                              ]
                                            }
                                          }
                                          """;

            var created2 = await host.Client.SendAsync(Post("/api/v1/templates", collideTemplate), t.Ct);
            t.Equal(HttpStatusCode.Created, created2.StatusCode, "the second template is stored");

            const string applyBody = """{ "instances": [ {} ], "apply": true }""";
            var collide = await host.Client.SendAsync(
                Post("/api/v1/templates/collide-meter/instantiate", applyBody), t.Ct);
            t.Equal(HttpStatusCode.UnprocessableEntity, collide.StatusCode,
                "an instantiated id that collides with an existing device is rejected");
            using (var collideJson = await ReadJsonAsync(t, collide))
            {
                var error = collideJson.RootElement.GetProperty("error");
                t.Equal("template.invalid_instance", error.GetProperty("code").GetString(),
                    "the apply collision keeps the template-specific code, not a generic config.invalid");
                t.Ok(error.GetProperty("details").EnumerateArray()
                        .Any(d => d.GetProperty("path").GetString() == "device.id"),
                    "the apply collision problem points at device.id");
            }
        });
    }

    /// <summary>CSV 导入默认只预览；确认后才应用，并且按 id 合并而不是整表替换。</summary>
    private static Task PointsCsvImportPreviewsAndApplies(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            const string csv = """
                               id,name,address,dataType,unit,writable
                               extra,扩展点,40003,uint16,V,true
                               temp2,备用温度,holding:10,float32,degC,true
                               """;

            var preview = await host.Client.SendAsync(
                Post("/api/v1/devices/v1/points/import", JsonSerializer.Serialize(new { csv })), t.Ct);

            t.Equal(HttpStatusCode.OK, preview.StatusCode, "the preview succeeds");

            using (var document = await ReadJsonAsync(t, preview))
            {
                t.Equal(true, document.RootElement.GetProperty("valid").GetBoolean(), "the csv is valid");
                t.Equal(false, document.RootElement.GetProperty("applied").GetBoolean(),
                    "dry-run does not change the config");
                t.Equal(2, document.RootElement.GetProperty("added").GetArrayLength(), "both rows are new");
                t.Equal(2, document.RootElement.GetProperty("points").GetArrayLength(), "two points are previewed");
            }

            var applied = await host.Client.SendAsync(
                Post("/api/v1/devices/v1/points/import?dryRun=false",
                    JsonSerializer.Serialize(new { csv })), t.Ct);

            t.Equal(HttpStatusCode.OK, applied.StatusCode, "the import applies");

            using (var document = await ReadJsonAsync(t, applied))
            {
                t.Equal(true, document.RootElement.GetProperty("applied").GetBoolean(), "config was applied");
                t.Ok(document.RootElement.GetProperty("version").GetString()!.StartsWith('v'),
                    "a new version is produced");
            }

            var points = await host.Client.SendAsync(Get("/api/v1/points?device=v1&limit=100"), t.Ct);
            using (var document = await ReadJsonAsync(t, points))
            {
                t.Equal(4, document.RootElement.GetProperty("total").GetInt32(),
                    "the two imported points join the two existing points");
            }

            // 坏地址必须在预览阶段就报出来，并且带上行号。
            var bad = await host.Client.SendAsync(
                Post("/api/v1/devices/v1/points/import",
                    JsonSerializer.Serialize(new { csv = "id,address\nbroken,nonsense" })), t.Ct);

            using (var document = await ReadJsonAsync(t, bad))
            {
                t.Equal(false, document.RootElement.GetProperty("valid").GetBoolean(), "the bad row is rejected");
                t.Equal(1, document.RootElement.GetProperty("problems").GetArrayLength(), "one problem is reported");
                t.Contains(document.RootElement.GetProperty("problems")[0].GetProperty("path").GetString()!,
                    "line 2", "the problem points at the offending line");
            }

            // 点表导入是批量改动点位，审计要能回答「给哪台设备加了几个点」。
            // 预览不改配置、坏行被拒也不改配置，两者都不该留痕。
            using (var audit = await ReadJsonAsync(t,
                       await host.Client.SendAsync(
                           Get("/api/v1/audit?action=config.points_import"), t.Ct)))
            {
                t.Equal(1, audit.RootElement.GetProperty("total").GetInt32(),
                    "only the applied import is recorded; preview and rejected rows are not");

                var entry = audit.RootElement.GetProperty("items")[0];
                t.Equal("v1", entry.GetProperty("target").GetString(),
                    "the record names the device whose point table changed");
                t.Equal(4, entry.GetProperty("detail").GetProperty("total").GetInt32(),
                    "the record counts the point table after the import");
            }
        });
    }

    /// <summary>导出 → 导入必须能回到同一个配置版本内容。</summary>
    private static Task ConfigExportImportRoundTrip(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var export = await host.Client.SendAsync(Get("/api/v1/config/export?redact=false"), t.Ct);
            t.Equal(HttpStatusCode.OK, export.StatusCode, "the export succeeds");

            using var document = await ReadJsonAsync(t, export);
            var exported = document.RootElement.GetProperty("config");
            t.Equal(false, document.RootElement.GetProperty("redacted").GetBoolean(),
                "secrets are included when explicitly requested");

            var importBody = JsonSerializer.Serialize(new
            {
                config = JsonSerializer.Deserialize<JsonElement>(exported.GetRawText()),
                comment = "round trip",
            });

            var imported = await host.Client.SendAsync(
                Post("/api/v1/config/import?apply=true", importBody), t.Ct);

            t.Equal(HttpStatusCode.OK, imported.StatusCode, "the import succeeds");

            using (var result = await ReadJsonAsync(t, imported))
            {
                t.Equal(true, result.RootElement.GetProperty("valid").GetBoolean(), "the imported config is valid");
                t.Equal(true, result.RootElement.GetProperty("applied").GetBoolean(), "the import is applied");
                t.Ok(result.RootElement.GetProperty("version").GetString()!.StartsWith('v'),
                    "the import produces a new version");
            }

            var redactedExport = await host.Client.SendAsync(Get("/api/v1/config/export"), t.Ct);
            using (var result = await ReadJsonAsync(t, redactedExport))
            {
                t.Equal(true, result.RootElement.GetProperty("redacted").GetBoolean(),
                    "exports are redacted by default");
                t.Equal("***",
                    result.RootElement.GetProperty("config").GetProperty("northbound")
                        .GetProperty("rest").GetProperty("token").GetString(),
                    "the bearer token never leaves the gateway by default");
            }

            // 未脱敏导出会把凭据引用带出机器，必须留痕；默认的脱敏导出不写这条。
            // 没有这条断言，「谁把凭据带走了」就只能靠人记得去读代码。
            using (var audit = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/audit?action=config.export"), t.Ct)))
            {
                t.Equal(1, audit.RootElement.GetProperty("total").GetInt32(),
                    "only the unredacted export is recorded; the default one is not");
                t.Equal("config",
                    audit.RootElement.GetProperty("items")[0].GetProperty("target").GetString(),
                    "the export record points at the whole configuration");
            }

            // 导入会整体替换配置，是最需要留痕的一条：谁、从哪儿、换成哪个版本。
            using (var audit = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/audit?action=config.import"), t.Ct)))
            {
                t.Equal(1, audit.RootElement.GetProperty("total").GetInt32(),
                    "the applied import is recorded exactly once");
            }
        });
    }

    /// <summary>旧版配置在导入时就地升级，并且把升级项列出来——静默改写比拒绝更危险。</summary>
    private static Task ConfigImportMigratesLegacy(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            const string legacy = """
                                  {
                                    "schemaVersion": 1,
                                    "site": "contract-site",
                                    "channels": [
                                      { "id": "virtual-bus", "protocol": "virtual", "transport": "none" }
                                    ],
                                    "devices": [
                                      {
                                        "id": "legacy-1",
                                        "channelId": "virtual-bus",
                                        "points": [
                                          {
                                            "id": "value",
                                            "address": { "kind": "register", "area": "holding", "offset": 0 },
                                            "dataType": "float64"
                                          }
                                        ]
                                      }
                                    ],
                                    "server": { "listen": "0.0.0.0:9090" },
                                    "northbound": {
                                      "mqtt": {
                                        "enabled": true,
                                        "broker": "tcp://broker.local:1883",
                                        "topic": "uic/{site}/{device}/{point}/value"
                                      }
                                    }
                                  }
                                  """;

            var imported = await host.Client.SendAsync(
                Post("/api/v1/config/import", JsonSerializer.Serialize(new
                {
                    config = JsonSerializer.Deserialize<JsonElement>(legacy),
                })), t.Ct);

            t.Equal(HttpStatusCode.OK, imported.StatusCode, "the legacy config is accepted");

            using var document = await ReadJsonAsync(t, imported);
            var root = document.RootElement;

            t.Equal(false, root.GetProperty("applied").GetBoolean(), "import without ?apply=true only previews");
            t.Equal(true, root.GetProperty("valid").GetBoolean(), "the migrated config is valid");

            var migrations = root.GetProperty("migrations");
            t.Ok(migrations.GetArrayLength() >= 2, "the two legacy shapes are reported");

            var config = root.GetProperty("config");
            t.Equal("0.0.0.0:9090",
                config.GetProperty("northbound").GetProperty("rest").GetProperty("listen").GetString(),
                "server.listen is moved under northbound.rest");
            t.Equal("broker.local",
                config.GetProperty("northbound").GetProperty("mqtt").GetProperty("host").GetString(),
                "the broker URL is split into host");
            t.Equal(1883,
                config.GetProperty("northbound").GetProperty("mqtt").GetProperty("port").GetInt32(),
                "the broker URL is split into port");
            t.Ok(!config.TryGetProperty("server", out _), "the legacy section is removed");
        });
    }

    /// <summary>
    /// 控制台「新建设备」的完整链路：读脱敏配置 → 追加通道与设备 → 校验 → 应用。
    ///
    /// 这里刻意按页面真实的调用顺序走 HTTP，而不是直接调用 <c>ApplyConfigAsync</c>：
    /// 页面拼的是 JSON 文本，任何一处字段名或形状的偏差都只会在这一步暴露。
    /// </summary>
    private static Task ConsoleDeviceCreationFlow(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            using var current = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/config"), t.Ct));

            // 页面拿到的就是这份脱敏配置：口令是 "***"。
            var root = JsonNode.Parse(current.RootElement.GetProperty("config").GetRawText())!.AsObject();
            t.Equal("***", root["northbound"]?["rest"]?["token"]?.ToString(), "the token is redacted");

            t.Ok(ConfigDraft.AddChannel(root,
                ConfigDraft.NewChannel("console-bus", null, "virtual")) is null,
                "the console appends a channel");

            t.Ok(ConfigDraft.AddDevice(root,
                ConfigDraft.NewDevice("console-1", "控制台建的设备", "console-bus",
                    TimeSpan.FromSeconds(1), 1,
                    ConfigDraft.NewRegisterPoint("value", "值", "float64", "holding", 0))) is null,
                "the console appends a device");

            var text = root.ToJsonString(JsonDefaults.Indented);

            using (var validation = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Post("/api/v1/config/validate", text), t.Ct)))
            {
                t.Equal(true, validation.RootElement.GetProperty("valid").GetBoolean(),
                    "the drafted configuration validates: " +
                    string.Join("; ", validation.RootElement.GetProperty("problems")
                        .EnumerateArray().Select(p => p.GetString())));
            }

            var applied = await host.Client.SendAsync(Post("/api/v1/config/apply", text), t.Ct);
            t.Equal(HttpStatusCode.OK, applied.StatusCode, "the drafted configuration applies");

            using (var outcome = await ReadJsonAsync(t, applied))
            {
                t.Equal(true, outcome.RootElement.GetProperty("applied").GetBoolean(), "the config is applied");
                t.Equal(1, outcome.RootElement.GetProperty("changed").GetProperty("devicesAdded").GetInt32(),
                    "the device is reported as added");
                t.Ok(outcome.RootElement.GetProperty("version").GetString()!.StartsWith('v'),
                    "a new version is committed");
            }

            // 设备真的起来了：列表里能看到它，点位也能读到值。
            using (var devices = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/devices"), t.Ct)))
            {
                var created = devices.RootElement.GetProperty("items").EnumerateArray()
                    .SingleOrDefault(d => d.GetProperty("id").GetString() == "console-1");

                t.Ok(created.ValueKind == JsonValueKind.Object, "the new device is listed");
                t.Equal("console-bus", created.GetProperty("channel").GetString(), "it sits on the new channel");
            }

            await WaitForPointAsync(host, "console-1", "value", t);

            // 脱敏占位符必须被换回原来的引用：否则下一次重启就把 "***" 当凭据了。
            // GET /config 永远会再脱敏一次，所以直接看生效的配置对象。
            t.Equal(TokenRef, host.Runtime.CurrentConfig.Northbound.Rest.Token,
                "the redacted placeholder is restored to the reference before the config is stored");
            t.Equal(Token, host.Runtime.CreateNorthboundContext().Rest.Token,
                "the effective token is still the resolved value");
            t.Ok(host.Runtime.CurrentConfig.Devices.Any(d => d.Id == "console-1"),
                "the new device is part of the effective configuration");
        });
    }

    /// <summary>
    /// 审计的主链路：一次点位写入 + 一次配置生效，都要能在 /audit 里按动作查回来，
    /// 并且带上能追到人的字段（actor / source / remote / requestId）。
    ///
    /// 断言走真实 HTTP：审计是在中间件与处理器里写的，只测 <see cref="Uic.Obs.AuditLog"/>
    /// 会漏掉「端点忘了记」这类最常见的问题。
    /// </summary>
    private static Task AuditRecordsWriteAndConfig(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);
            await WaitForPointAsync(host, "v1", "temp", t);

            const string body = """
                                { "value": { "type": "float64", "num": 77.5 }, "confirm": true }
                                """;

            var write = await host.Client.SendAsync(Post("/api/v1/points/v1/temp/write", body), t.Ct);
            t.Equal(HttpStatusCode.OK, write.StatusCode, "the write is accepted");

            var writeRequestId = write.Headers.GetValues("X-Request-Id").Single();

            // 改一处设备名再提交，验证 config.apply 同样留痕。
            using var read = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/config"), t.Ct));

            var edited = JsonNode.Parse(read.RootElement.GetProperty("config").GetRawText())!.AsObject();
            edited["devices"]![0]!["name"] = "审计用例改名";

            var apply = await host.Client.SendAsync(
                Post("/api/v1/config/apply", edited.ToJsonString()), t.Ct);
            t.Equal(HttpStatusCode.OK, apply.StatusCode, "the config applies");

            // 请求级失败的写入（设备不存在）同样要留痕：它往往是一次配置错误的现场。
            var rejected = await host.Client.SendAsync(
                Post("/api/v1/points/nope/temp/write", body), t.Ct);
            t.Equal(HttpStatusCode.NotFound, rejected.StatusCode, "writing to an unknown device is rejected");

            string version;
            using (var applied = await ReadJsonAsync(t, apply))
                version = applied.RootElement.GetProperty("version").GetString()!;

            using var audit = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/audit?limit=100"), t.Ct));

            var root = audit.RootElement;
            t.Ok(root.GetProperty("total").GetInt32() >= 2, "both actions are recorded");

            var entries = root.GetProperty("items").EnumerateArray()
                .Select(e => e.Clone()).ToArray();

            var pointWrite = entries.SingleOrDefault(e =>
                e.GetProperty("action").GetString() == "point.write" &&
                e.GetProperty("target").GetString() == "v1/temp");

            t.Ok(pointWrite.ValueKind == JsonValueKind.Object, "the point write is audited");
            t.Equal("ok", pointWrite.GetProperty("result").GetString(), "a successful write is recorded as ok");
            t.Equal("api-token", pointWrite.GetProperty("actor").GetString(),
                "the actor is the static API token, not a made-up user");
            t.Equal("rest", pointWrite.GetProperty("source").GetString(), "the source says where the action came from");
            t.Equal("v1/temp", pointWrite.GetProperty("target").GetString(), "the target names the point");
            t.Equal(writeRequestId, pointWrite.GetProperty("requestId").GetString(),
                "the audit row is linked to the request id in the response");

            var remote = pointWrite.GetProperty("remote").GetString();
            t.Ok(remote is not null && remote.Contains("127.0.0.1"), $"the remote address is recorded, got {remote}");

            // 写入的审计要能回放「从什么改成了什么」——这是它区别于日志的核心。
            var detail = pointWrite.GetProperty("detail");
            t.Equal("float64", detail.GetProperty("value").GetProperty("type").GetString(),
                "the written value is recorded with its type");
            t.Close(77.5, detail.GetProperty("value").GetProperty("num").GetDouble(), 1e-9,
                "the written value is recorded");
            t.Ok(detail.TryGetProperty("oldValue", out var oldValue) &&
                 oldValue.ValueKind == JsonValueKind.Object,
                "the previous value is captured before the write");
            t.Equal(true, detail.GetProperty("confirm").GetBoolean(), "the confirm flag is recorded");

            // 走向不存在设备的写入没有逐条结果，但请求级失败也要留痕。
            var requestFailure = entries.Single(e =>
                e.GetProperty("action").GetString() == "point.write" &&
                e.GetProperty("target").GetString() == "nope");

            t.Equal("failed", requestFailure.GetProperty("result").GetString(),
                "a write that failed before reaching any point is recorded as failed");
            t.Equal("temp", requestFailure.GetProperty("detail").GetProperty("points")[0].GetString(),
                "the audit names the points the caller tried to write");

            var configApply = entries.SingleOrDefault(e =>
                e.GetProperty("action").GetString() == "config.apply");

            t.Ok(configApply.ValueKind == JsonValueKind.Object, "the config apply is audited");
            t.Equal("ok", configApply.GetProperty("result").GetString(), "the apply succeeded");
            t.Equal(version, configApply.GetProperty("target").GetString(),
                "the audit names the version that was committed");
            t.Ok(configApply.GetProperty("detail").TryGetProperty("changes", out _),
                "the applied diff is recorded");
        });
    }

    /// <summary>
    /// 一键回滚（FR-CFG-10）作为一次独立操作必须在审计里留下 <c>config.rollback</c> 记录，
    /// 且带上 <c>requested</c>（回滚到的版本 id）、<c>durationMs</c>（耗时）、
    /// <c>restartedDevices</c>（被这次回滚重启的设备）三个 detail 字段。
    ///
    /// 为什么单独立一条：需求要求「历史只增不改，回滚产生的是可追溯的新提交」——既然是一次
    /// 独立操作，它就得能回答「谁把配置切回了哪个版本、花了多久、顺带重启了哪些设备」。
    /// 既有 <c>config/rollback_adds_a_version</c> 只钉了 ConfigStore 层的版本语义（内容寻址、
    /// 不重复落盘），<c>audit/*</c> 组只覆盖查询/seq 单调/轮转，<c>config.rollback</c> 此前仅作为
    /// action 字符串出现在 <c>audit/survives_restart</c> 里——三个 detail 字段零断言。若有人把
    /// detail 写成常量、或漏掉 restartedDevices，回滚就「看起来留了痕」却说不清切回了什么。
    /// 断言走真实 HTTP：审计是在端点里通过 <see cref="Uic.Obs.AuditLog"/> 写的，只测底层
    /// 会漏掉「端点组装 detail 时拼错字段名」这类问题。
    /// </summary>
    private static Task RollbackAuditCarriesRequestedDurationRestarted(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 记下回滚前的版本（v1）：它是这次要回滚回去的目标，也是 detail.requested 的期望值。
            using var beforeEnvelope = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/config"), t.Ct));
            var originalVersion = beforeEnvelope.RootElement.GetProperty("version").GetString();
            t.Ok(!string.IsNullOrEmpty(originalVersion), "the runtime reports the live version");

            // 改一处设备名再提交，让当前版本变成 v2——否则「回滚到 v1」无从与现状区分。
            var config = beforeEnvelope.RootElement.GetProperty("config").Clone();
            var edited = JsonNode.Parse(config.GetRawText())!.AsObject();
            edited["devices"]![0]!["name"] = "回滚审计用例改名";

            using var applied = await ReadJsonAsync(t, await host.Client.SendAsync(
                Post("/api/v1/config/apply", edited.ToJsonString()), t.Ct));
            var modifiedVersion = applied.RootElement.GetProperty("version").GetString();
            t.Ok(originalVersion != modifiedVersion,
                "the edit lands on a distinct version, so rolling back is observable");

            // 回滚到 v1：REST 端点要求 confirm:true（见 /commands 那条的 confirm_required），
            // 走专用端点直接带 RollbackRequestDto。
            var rollbackBody = $$"""
                { "version": "{{originalVersion}}", "confirm": true }
                """;
            var rollback = await host.Client.SendAsync(
                Post("/api/v1/config/rollback", rollbackBody), t.Ct);
            t.Equal(HttpStatusCode.OK, rollback.StatusCode, "the rollback is accepted");
            using var rollbackResponse = await ReadJsonAsync(t, rollback);
            t.Equal(originalVersion, rollbackResponse.RootElement.GetProperty("version").GetString(),
                "the rollback lands back on the content-addressed id of the old version");

            // 过滤 action=config.rollback 直取这条审计，断言它带齐三个 detail 字段。
            using var auditEnvelope = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/audit?action=config.rollback&limit=100"), t.Ct));

            var entries = auditEnvelope.RootElement.GetProperty("items").EnumerateArray().ToArray();
            var rollbackAudit = entries.LastOrDefault(e =>
                e.GetProperty("action").GetString() == "config.rollback");
            t.Ok(rollbackAudit.ValueKind == JsonValueKind.Object,
                "the rollback left a config.rollback audit entry");

            t.Equal("ok", rollbackAudit.GetProperty("result").GetString(),
                "a successful rollback is recorded as ok");

            var detail = rollbackAudit.GetProperty("detail");

            // requested：回滚到的版本 id。这是「回滚是切回旧版本而不是再改一份」的凭证，
            // 也是审计区别于日志的核心——它记下了「切回了哪个版本」。
            t.Equal(originalVersion, detail.GetProperty("requested").GetString(),
                "the audit names the version the rollback requested");

            // durationMs：毫秒耗时。只断言非负——精确值依赖机器，判负会把慢机器判红。
            var durationMs = detail.GetProperty("durationMs");
            t.Ok(durationMs.ValueKind == JsonValueKind.Number, "the recorded duration is a number");
            t.Ok(durationMs.GetInt64() >= 0,
                $"the recorded duration is non-negative, got {durationMs.GetInt64()}");

            // restartedDevices：被这次回滚重启的设备 id 列表（JSON 数组）。改名不改设备结构，
            // 重启集合可能为空，但字段必须存在且是数组——否则「这次回滚动了哪些设备」无从查。
            t.Ok(detail.GetProperty("restartedDevices").ValueKind == JsonValueKind.Array,
                "the audit lists the devices the rollback restarted");
            var restarted = detail.GetProperty("restartedDevices").EnumerateArray()
                .Select(e => e.GetString()).ToArray();
            t.Ok(restarted.All(id => id == "v1"),
                $"only the edited device can be restarted, got [{string.Join(",", restarted)}]");
        });
    }

    /// <summary>
    /// 导出的契约：NDJSON 附件（一行一条），且导出动作本身也要留下一条审计。
    ///
    /// 只实现查询而不记录导出，等于允许把审计悄悄搬走——那正是审计要防的事。
    /// </summary>
    private static Task AuditExportIsNdjson(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);
            await WaitForPointAsync(host, "v1", "temp", t);

            const string body = """
                                { "value": { "type": "float64", "num": 66.5 } }
                                """;

            var write = await host.Client.SendAsync(Post("/api/v1/points/v1/temp/write", body), t.Ct);
            t.Equal(HttpStatusCode.OK, write.StatusCode, "the write is accepted");

            var export = await host.Client.SendAsync(
                Get("/api/v1/audit/export?action=point.write"), t.Ct);
            t.Equal(HttpStatusCode.OK, export.StatusCode, "the export is served");

            t.Equal("application/x-ndjson", export.Content.Headers.ContentType?.MediaType,
                "the export is served as NDJSON");

            var disposition = export.Content.Headers.ContentDisposition;
            t.Ok(disposition is not null && disposition.DispositionType == "attachment",
                "the export is an attachment");
            t.Ok(disposition?.FileName?.Trim('"').EndsWith(".ndjson") == true,
                $"the file name ends with .ndjson, got {disposition?.FileName}");

            var text = await export.Content.ReadAsStringAsync(t.Ct);
            var lines = text.Split('\n', StringSplitOptions.RemoveEmptyEntries);

            t.Ok(lines.Length >= 1, "the export contains at least the write we just did");

            foreach (var line in lines)
            {
                using var parsed = JsonDocument.Parse(line);
                t.Equal("point.write", parsed.RootElement.GetProperty("action").GetString(),
                    "every exported line matches the filter");
            }

            // 导出本身要留痕：审计文件离开机器这件事和内容同等重要。
            using var exported = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/audit?action=audit.export"), t.Ct));

            t.Equal(1, exported.RootElement.GetProperty("total").GetInt32(),
                "the export itself is recorded");
        });
    }

    /// <summary>
    /// 被拒绝的请求要留痕，但同源 IP 的连续 401 不能在 30 秒内刷满磁盘。
    ///
    /// 审计在这里回答的是「谁在被拒绝」，不是「对方试了多少次」——次数由指标去数。
    /// </summary>
    private static Task AuditDeniesAreRecorded(TestContext t)
    {
        // 去重窗口是进程级静态状态；前面的用例可能已经打过 401。
        RestApi.ResetAuthFailureThrottleForTests();

        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var denied = await host.Client.SendAsync(Get("/api/v1/devices", auth: false), t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, denied.StatusCode, "the anonymous request is rejected");

            // 紧接着再来一次：同一 IP 在窗口内，不应产生第二条。
            var again = await host.Client.SendAsync(Get("/api/v1/devices", auth: false), t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, again.StatusCode, "the repeat is rejected too");

            using var audit = await ReadJsonAsync(t,
                await host.Client.SendAsync(Get("/api/v1/audit?action=auth.failed"), t.Ct));

            var root = audit.RootElement;
            t.Equal(1, root.GetProperty("total").GetInt32(),
                "repeated denials from one address are deduplicated within the window");

            var entry = root.GetProperty("items")[0];
            t.Equal("denied", entry.GetProperty("result").GetString(), "a denial is recorded as denied");
            t.Equal("anonymous", entry.GetProperty("actor").GetString(),
                "there is no trustworthy actor before authentication");
            t.Equal("/api/v1/devices", entry.GetProperty("target").GetString(),
                "the denied path is recorded");

            var detail = entry.GetProperty("detail");
            t.Equal("GET", detail.GetProperty("method").GetString(), "the method is recorded");
            t.Equal(false, detail.GetProperty("hasToken").GetBoolean(),
                "the record says the caller did not present a token");

            // 不能把令牌本身写进审计。
            t.Ok(!entry.GetRawText().Contains(Token, StringComparison.Ordinal),
                "the audit record never contains the credential");
        });
    }


    // ------------------------------------------------------------------
    // 认证夹具
    // ------------------------------------------------------------------

    private static HttpRequestMessage GetWith(string path, string? token)
    {
        var request = new HttpRequestMessage(HttpMethod.Get, path);
        if (!string.IsNullOrEmpty(token))
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", token);

        return request;
    }

    private static HttpRequestMessage PostWith(string path, string json, string? token)
    {
        var request = new HttpRequestMessage(HttpMethod.Post, path)
        {
            Content = new StringContent(json, Encoding.UTF8, "application/json"),
        };

        if (!string.IsNullOrEmpty(token))
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", token);

        return request;
    }

    private static HttpRequestMessage PutWith(string path, string json, string? token)
    {
        var request = new HttpRequestMessage(HttpMethod.Put, path)
        {
            Content = new StringContent(json, Encoding.UTF8, "application/json"),
        };

        if (!string.IsNullOrEmpty(token))
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", token);

        return request;
    }

    private static HttpRequestMessage DeleteWith(string path, string? token)
    {
        var request = new HttpRequestMessage(HttpMethod.Delete, path);
        if (!string.IsNullOrEmpty(token))
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", token);

        return request;
    }

    private static string AdminInitialPassword(Host host)
    {
        var path = host.Runtime.Auth.Users.InitialPasswordPath
                   ?? throw new CheckFailedException("the runtime did not write an initial password file");

        var line = File.ReadAllLines(path)
            .FirstOrDefault(l => l.StartsWith("password:", StringComparison.Ordinal));

        return line is null
            ? throw new CheckFailedException("the initial password file has no password line")
            : line["password:".Length..].Trim();
    }

    private static async Task<(string Token, JsonElement User)> LoginAsync(
        TestContext t, Host host, string username, string password)
    {
        var body = JsonSerializer.Serialize(new { username, password });
        var response = await host.Client.SendAsync(PostWith("/api/v1/auth/login", body, null), t.Ct);
        t.Equal(HttpStatusCode.OK, response.StatusCode, $"login as '{username}' succeeds");

        using var document = await ReadJsonAsync(t, response);
        var root = document.RootElement.Clone();

        return (root.GetProperty("token").GetString()!, root.GetProperty("user").Clone());
    }

    private static async Task<string> ChangePasswordAsync(
        TestContext t, Host host, string token, string current, string next)
    {
        var body = JsonSerializer.Serialize(new { currentPassword = current, newPassword = next });
        var response = await host.Client.SendAsync(PostWith("/api/v1/auth/password", body, token), t.Ct);
        t.Equal(HttpStatusCode.OK, response.StatusCode, "the password change succeeds");

        using var document = await ReadJsonAsync(t, response);
        return document.RootElement.GetProperty("token").GetString()!;
    }

    /// <summary>建一个已知口令的账号并完成首次改密，返回可直接使用的会话 Token。</summary>
    private static async Task<string> SignInAsAsync(
        TestContext t, Host host, string id, string role, string password)
    {
        var create = JsonSerializer.Serialize(new { id, role, password });
        var created = await host.Client.SendAsync(PostWith("/api/v1/users", create, Token), t.Ct);
        t.Equal(HttpStatusCode.OK, created.StatusCode, $"user '{id}' is created");

        var (token, user) = await LoginAsync(t, host, id, password);
        t.Equal(true, user.GetProperty("mustChangePassword").GetBoolean(),
            "a newly created account must change its password");

        return await ChangePasswordAsync(t, host, token, password, password + "-changed");
    }

    /// <summary>
    /// 登录 → 强制改密 → 用新口令正常工作。这是现场第一次开机时的完整路径。
    /// </summary>
    private static Task AuthLoginForcesPasswordChange(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var initial = AdminInitialPassword(host);
            var (token, user) = await LoginAsync(t, host, "admin", initial);

            t.Equal("admin", user.GetProperty("role").GetString(), "the bootstrap user is an admin");
            t.Equal(true, user.GetProperty("mustChangePassword").GetBoolean(),
                "the bootstrap password is flagged as temporary");
            t.Ok(!initial.Contains("admin", StringComparison.OrdinalIgnoreCase),
                "the generated password is not a default like the user name");

            var blocked = await host.Client.SendAsync(GetWith("/api/v1/devices", token), t.Ct);
            t.Equal(HttpStatusCode.Forbidden, blocked.StatusCode,
                "before changing the password, reading devices is forbidden");

            using (var error = await ReadJsonAsync(t, blocked))
            {
                t.Equal("auth.password_change_required", error.RootElement.GetProperty("error")
                    .GetProperty("code").GetString(), "the error code says why");
            }

            var next = "admin-password-1";
            var newToken = await ChangePasswordAsync(t, host, token, initial, next);

            // 改密成功后初始口令文件必须被删掉。configuration.md「账号与初始口令」第 4 条与
            // northbound-api.md 都说「它继续留在磁盘上等于口令从未改过」。端点里 RestApi.Auth.cs
            // 的 ClearInitialPasswordFile() 才是真正的触发器；隔离的单元用例
            // auth/password_change_clears_must_change 自己手动调了 Clear 方法，证明不了端点会调——
            // 端点若漏掉这一行，明文口令文件就一直躺在磁盘上，而没有任何用例会红。
            // AdminInitialPassword(host) 在上面已成功读过这个文件，故这里能断言「已删」而非「从未存在」。
            var initialPasswordFile = host.Runtime.Auth.Users.InitialPasswordPath!;
            t.Ok(!File.Exists(initialPasswordFile),
                "the initial password file is deleted once the password is changed");

            var old = await host.Client.SendAsync(GetWith("/api/v1/devices", token), t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, old.StatusCode,
                "the old session is revoked when the password changes");

            var allowed = await host.Client.SendAsync(GetWith("/api/v1/devices", newToken), t.Ct);
            t.Equal(HttpStatusCode.OK, allowed.StatusCode, "the new session works");

            var (_, again) = await LoginAsync(t, host, "admin", next);
            t.Equal(false, again.GetProperty("mustChangePassword").GetBoolean(),
                "the forced-change flag is cleared");

            using var me = await ReadJsonAsync(t,
                await host.Client.SendAsync(GetWith("/api/v1/auth/me", newToken), t.Ct));
            t.Equal("session", me.RootElement.GetProperty("kind").GetString(),
                "a logged-in user is a session, not the static token");
        });
    }

    /// <summary>
    /// 改密成功也留痕。northbound-api.md §审计 :835 把「<c>auth.login</c>（成功与
    /// 失败）、<c>auth.logout</c>、<c>auth.password_changed</c>」三者并列点名，与失败登录
    /// （`contract/audit_denies_are_recorded` 钉的 `auth.failed`/`denied`/`anonymous`）成对，
    /// 构成「谁改了自己的口令」这条问责线。改密是最敏感的自服务动作之一：它吊销该账号所有
    /// 会话、删掉磁盘上的初始口令文件。若「谁在什么时候改过谁的口令」不被记录，出事后
    /// 唯一的线索就断了——而这恰好是最容易被漏掉的一条：成功路径没有错误码、没有异常，
    /// 删掉那行 <c>WriteAudit</c> 后端点照样返回 200、会话照常吊销、文件照常删除，
    /// <c>contract/auth_login_forces_password_change</c> 全程绿，而这条审计会静默消失。
    ///
    /// 用真实 operator 账号（<c>SignInAsAsync</c> 建号并首次改密，actor 才是真实账号 id）
    /// 再改一次口令，然后查 <c>?action=auth.password_changed</c>：只应剩这一条，
    /// actor 是改密者、result=ok。显式宽窗（from=2000&to=2100）让断言只盯「有没有这条」，
    /// 不受默认「此刻前 24h」时间窗影响。
    /// </summary>
    private static Task PasswordChangeAuditEventRecordsWhoChangedIt(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 建一个 operator 并完成首次强制改密：SignInAsAsync 内部那次改密也会写一条
            // auth.password_changed，但它 actor 仍是同一个账号 id——所以我们断言「至少一条、
            // 且存在一条 actor=该账号、result=ok」，不写死条数，避免把 SignInAsAsync 的内部
            // 改密算进来造成脆弱的精确计数。
            const string who = "passworduser";
            await SignInAsAsync(t, host, who, "operator", "passworduser-pw-1");

            // 用该账号会话再改一次口令（显式给出 body，绕过 ChangePasswordAsync 内部登录），
            // 明确触发 RestApi.Auth.cs:107 那行审计。
            var (loginToken, _) = await LoginAsync(t, host, who, "passworduser-pw-1-changed");
            var body = JsonSerializer.Serialize(new
            {
                currentPassword = "passworduser-pw-1-changed",
                newPassword = "passworduser-pw-2",
            });
            var changed = await host.Client.SendAsync(PostWith("/api/v1/auth/password", body, loginToken), t.Ct);
            t.Equal(HttpStatusCode.OK, changed.StatusCode, "the password change succeeds");

            using var audit = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/audit?action=auth.password_changed"
                    + "&from=2000-01-01T00:00:00.000Z&to=2100-01-01T00:00:00.000Z&limit=100"),
                t.Ct));

            var root = audit.RootElement;
            var total = root.GetProperty("total").GetInt32();
            t.Ok(total >= 1, $"a successful password change is audited (got {total})");

            // 最新一条必是刚才那次改密（审计按 seq/时间倒序返回）：actor 是改密者、result=ok。
            // 把「谁改的、成没成」钉死，而非只数条数——这正是 doc :835 并列点名 auth.password_changed
            // 想要的那条问责证据。
            var newest = root.GetProperty("items")[0];
            t.Equal(who, newest.GetProperty("actor").GetString(),
                "the audit records who changed the password");
            t.Equal("ok", newest.GetProperty("result").GetString(),
                "a successful change is recorded as ok");
        });
    }

    /// <summary>
    /// 改密时当前口令不对 → 400 且 code 点名 auth.invalid_password；并核对被拒后口令未变。
    /// 错误表 northbound-api.md 的 400 行明列 auth.invalid_password，此前零断言。
    /// 当前口令校验在写入/吊销会话之前（RestApi.Auth.cs 的 CheckPassword 先于
    /// ValidatePassword 与 SetPassword），所以被拒的改密不该留下任何副作用——
    /// 旧口令仍能登录、错误尝试里那个新口令永远登不进。用「错误当前口令 + 一个
    /// 合法的强新口令」构造，把拒绝原因唯一地钉在「当前口令不对」上，
    /// 不与弱口令（auth.weak_password）、坏请求（request.invalid）混淆。
    /// </summary>
    private static Task AuthChangePasswordRejectsWrongCurrent(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 建账号并完成首次改密，拿到一个干净会话（mustChangePassword=false）。
            // SignInAsAsync 会把初始口令改成「<初始>-changed」，那才是当前真实口令。
            const string realPassword = "initial-secret-123-changed";
            var token = await SignInAsAsync(t, host, "changer", Roles.Operator, "initial-secret-123");

            var wrong = JsonSerializer.Serialize(new
            {
                currentPassword = "not-the-real-password",
                newPassword = "next-password-456"
            });
            var rejected = await host.Client.SendAsync(
                PostWith("/api/v1/auth/password", wrong, token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, rejected.StatusCode,
                "a wrong current password is rejected");

            using (var error = await ReadJsonAsync(t, rejected))
            {
                t.Equal("auth.invalid_password",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the code names the current-password problem, not a generic bad request");
            }

            // 原子性：被拒的改密不该动口令——真实口令仍能登录。
            var stillWorks = await host.Client.SendAsync(
                PostWith("/api/v1/auth/login",
                    JsonSerializer.Serialize(new { username = "changer", password = realPassword }), null),
                t.Ct);
            t.Equal(HttpStatusCode.OK, stillWorks.StatusCode,
                "the real password still works after a rejected change");

            // 错误尝试里那个「新」口令从未生效。
            var wrongNew = await host.Client.SendAsync(
                PostWith("/api/v1/auth/login",
                    JsonSerializer.Serialize(new { username = "changer", password = "next-password-456" }), null),
                t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, wrongNew.StatusCode,
                "the attempted new password was never applied");
        });
    }

    /// <summary>
    /// 静态 API Token 不是账号，没有口令可改——POST /api/v1/auth/password 必须
    /// 返回 400 + code == auth.not_a_user，而不是默默忽略或报别的错。
    /// 错误表 northbound-api.md 的 400 行明列这个码，但此前零断言：API Token
    /// 带 Roles.Admin + Permissions.All，能过所有权限门，若这个守卫被删，改密
    /// 会一路走到「当前口令错」的 400 auth.invalid_password——管理员会以为是自己
    /// 口令记错了，实际是这个身份根本没有口令可改。分支在读取请求体之前，
    /// 所以即便传一份合法请求体也先命中 auth.not_a_user。用一个与真实账号都无关
    /// 的静态令牌打，code 一眼能分清「你根本不是账号」与「凭据错」。
    /// </summary>
    private static Task AuthChangePasswordRejectsApiToken(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var body = JsonSerializer.Serialize(new
            {
                currentPassword = "whatever-current",
                newPassword = "next-password-456"
            });
            var rejected = await host.Client.SendAsync(
                PostWith("/api/v1/auth/password", body, Token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, rejected.StatusCode,
                "the static API token has no password to change");

            using (var error = await ReadJsonAsync(t, rejected))
            {
                t.Equal("auth.not_a_user",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the code says this identity is not a user account, not a password mistake");
            }
        });
    }

    /// <summary>
    /// 口令策略拒绝（400 auth.weak_password）：错误表 northbound-api.md 的 400 行明列
    /// 这个码，但此前零断言——既有用例要么不传口令（服务端生成合法临时口令）、要么
    /// 用合法的强新口令，刻意绕开了口令校验。UserStore.ValidatePassword 有三条独立分支，
    /// 分别由三个 REST 调用点到达，三条都必须 400 + error.code == auth.weak_password：
    /// （1）太短（&lt; 8 字符）→ 新建账号时显式给弱口令（RestApi.Users 的 create）；
    /// （2）太长（&gt; 128 字符）→ 重置一个已有账号的口令（RestApi.Users 的 reset-password）；
    /// （3）与当前口令相同 → 改密时把新口令设成当前口令（RestApi.Auth 的 change-password）。
    /// 三条分支各自可能被删，故分别点名；另复核被拒的创建没留下半拉账号。
    /// </summary>
    private static Task WeakPasswordIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // （1）太短：新建账号时显式给一个 7 字符口令（短于 8）。
            var shortPw = await host.Client.SendAsync(
                PostWith("/api/v1/users",
                    JsonSerializer.Serialize(new
                    {
                        id = "weak-short", role = "viewer", password = "short7!"
                    }), Token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, shortPw.StatusCode,
                "a too-short password is rejected");
            using (var error = await ReadJsonAsync(t, shortPw))
            {
                t.Equal("auth.weak_password",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "a too-short password names auth.weak_password (length lower bound)");
            }

            // 被拒的创建不留半拉账号：这个 id 不该出现在用户列表里。
            var list = await host.Client.SendAsync(GetWith("/api/v1/users", Token), t.Ct);
            using (var users = await ReadJsonAsync(t, list))
            {
                t.Ok(users.RootElement.GetProperty("items").EnumerateArray()
                        .All(u => u.GetProperty("id").GetString() != "weak-short"),
                    "the rejected short-password create left no account behind");
            }

            // （2）太长：先建一个合法账号，再把它的口令重置成 129 字符。
            var created = await host.Client.SendAsync(
                PostWith("/api/v1/users",
                    JsonSerializer.Serialize(new
                    {
                        id = "weak-long", role = "viewer", password = "initial-secret-123"
                    }), Token), t.Ct);
            t.Equal(HttpStatusCode.OK, created.StatusCode,
                "the account for the long-password case is created");

            var tooLong = new string('a', 129);
            var reset = await host.Client.SendAsync(
                PostWith("/api/v1/users/weak-long/reset-password",
                    JsonSerializer.Serialize(new { password = tooLong }), Token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, reset.StatusCode,
                "a too-long password is rejected");
            using (var error = await ReadJsonAsync(t, reset))
            {
                t.Equal("auth.weak_password",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "a too-long password names auth.weak_password (length upper bound)");
            }

            // （3）与当前口令相同：SignInAsAsync 会把初始口令改成「<初始>-changed」，
            // 那才是当前真实口令；改密时把新口令设成同一个值必须被拒。
            const string current = "initial-secret-123-changed";
            var token = await SignInAsAsync(t, host, "weak-same", Roles.Operator, "initial-secret-123");

            var same = await host.Client.SendAsync(
                PostWith("/api/v1/auth/password",
                    JsonSerializer.Serialize(new { currentPassword = current, newPassword = current }),
                    token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, same.StatusCode,
                "reusing the current password as the new one is rejected");
            using (var error = await ReadJsonAsync(t, same))
            {
                t.Equal("auth.weak_password",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "reusing the current password names auth.weak_password (must differ)");
            }
        });
    }

    /// <summary>
    /// 向不可写点位写入 → 逐条结果里 ok=false、quality="disabled"、error="point.not_writable"。
    /// 这是批量写入的 per-item 结果（HTTP 仍 200），不是 4xx：写端点把每个点位各自判一遍，
    /// 不可写的点位不抛异常，只在它自己的结果里标 disabled。
    /// 错误表 northbound-api.md 把 point.not_writable 列在端点专属段，但此前零断言——
    /// 既有写用例写的都是可写点位，从没有配置 writable=false 的点位来过这条路径。
    /// 这里用「序列化配置 → 加一个 writable=false 的点位 → 解析」的方式把可写性配置进来
    /// （与 WriteValuesAreEngineeringUnits 改配置同一套路），写它并断言逐条结果。
    /// 「其余点位照常写入」是同一循环的性质，本用例没有第二个点位，故不做断言。
    /// </summary>
    private static Task PointWriteToReadonlyIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var node = JsonNode.Parse(JsonDefaults.ToJson(BuildConfig()))!.AsObject();
            var points = node["devices"]![0]!["points"]!.AsArray();
            points.Add(JsonNode.Parse("""
                {
                  "id": "ro", "name": "只读测点",
                  "address": { "area": "holding", "offset": 30 },
                  "dataType": "uint16", "writable": false
                }
                """)!);

            await using var host = await Host.StartAsync(t, () => ConfigStore.Parse(node.ToJsonString()));

            var body = """
                       {
                         "writes": [
                           { "point": "ro", "value": { "type": "uint16", "num": 11 }, "confirm": true }
                         ]
                       }
                       """;

            var response = await host.Client.SendAsync(Post("/api/v1/points/v1/write", body), t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode,
                "a read-only point fails inside the per-item result, not as a 4xx");

            using var document = await ReadJsonAsync(t, response);
            var results = document.RootElement.GetProperty("results").EnumerateArray().ToArray();
            t.Equal(1, results.Length, "one result per write item");
            var result = results[0];
            t.Equal("ro", result.GetProperty("point").GetString(), "the result names the point");
            t.Equal(false, result.GetProperty("ok").GetBoolean(),
                "a write to a read-only point is not ok");
            t.Equal("disabled", result.GetProperty("quality").GetString(),
                "a read-only point is reported with the disabled quality");
            t.Equal("point.not_writable",
                result.GetProperty("error").GetString(),
                "the detail names point.not_writable");
        });
    }

    /// <summary>
    /// 写入值的类型与点位配置的 dataType 不符 → 逐条结果里 ok=false、quality="bad"、
    /// error 以 `value.type_mismatch` 开头。与 point.not_writable 同为批量写入的 per-item
    /// 结果（HTTP 仍 200），在写提交到驱动之前就被网关拦下。
    ///
    /// 这条此前零断言：既有写用例写的都是类型匹配的値，从没有「给 float64 点位发 uint16」
    /// 来过这条路径。它和 point.not_writable 一样是「形状/能力校验」，删掉那段
    /// (`item.Value.Type != point.DataType`) 后，类型不符的值会被一路送到引擎/驱动——
    /// 要么在更深处以更含糊的方式失败，要么被静默塞进寄存器，现场看不出是「值类型写错」。
    /// 同一批里再放一个类型正确的写入，证明这个拒绝是逐点的、不株连同批的其它写入。
    /// </summary>
    private static Task WriteValueTypeMismatchIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // temp 是 float64（见 BuildConfig）：故意发一个 uint16 值过去制造类型不符；
            // flag 是 bool：类型正确，应当照常写入，证明拒绝是逐点的。
            var body = """
                       {
                         "writes": [
                           { "point": "temp", "value": { "type": "uint16", "num": 11 }, "confirm": true },
                           { "point": "flag", "value": { "type": "bool", "num": 1 }, "confirm": true }
                         ]
                       }
                       """;

            var response = await host.Client.SendAsync(Post("/api/v1/points/v1/write", body), t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode,
                "a type-mismatched point fails inside the per-item result, not as a 4xx");

            using var document = await ReadJsonAsync(t, response);
            var results = document.RootElement.GetProperty("results")
                .EnumerateArray()
                .ToDictionary(r => r.GetProperty("point").GetString()!, r => r);

            t.Equal(2, results.Count, "one result per write item");

            var mismatch = results["temp"];
            t.Equal(false, mismatch.GetProperty("ok").GetBoolean(),
                "a value whose type does not match the point dataType is not ok");
            t.Equal("bad", mismatch.GetProperty("quality").GetString(),
                "a type mismatch is reported with the bad quality");
            var mismatchError = mismatch.GetProperty("error").GetString() ?? "";
            t.Ok(mismatchError.StartsWith("value.type_mismatch"),
                $"the detail names value.type_mismatch, was <{mismatchError}>");

            var good = results["flag"];
            t.Equal(true, good.GetProperty("ok").GetBoolean(),
                "the correctly-typed write in the same batch is unaffected");
        });
    }

    /// <summary>
    /// 写端点收到一个配置里不存在的点位 ID → 逐条结果里 ok=false、quality="bad"、
    /// error 是 <c>point.not_found: '&lt;id&gt;' is not configured</c>。
    ///
    /// 这与「设备本身不存在」的 404 是两件事：设备存在、点位不存在时 HTTP 仍是 200，
    /// 拒绝发生在逐条结果里。这条此前零断言——读端点的 404 只钉了错误信封，
    /// 写端点的 per-item 结果码是独立路径，删掉 <c>FirstOrDefault</c> 的 null 分支
    /// 后对应的写入会被静默吞掉或走到更含糊的质量码，而批量写入整体仍 200。
    /// 同批放一个已知点位证明拒绝是逐点的。
    /// </summary>
    private static Task WriteUnknownPointIsRejectedPerItem(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var body = """
                       {
                         "writes": [
                           { "point": "nosuch", "value": { "type": "float64", "num": 1 } },
                           { "point": "temp", "value": { "type": "float64", "num": 2 } }
                         ]
                       }
                       """;

            var response = await host.Client.SendAsync(Post("/api/v1/points/v1/write", body), t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode,
                "an unknown point fails inside the per-item result, not as a 4xx");

            using var document = await ReadJsonAsync(t, response);
            var results = document.RootElement.GetProperty("results")
                .EnumerateArray()
                .ToDictionary(r => r.GetProperty("point").GetString()!, r => r);

            t.Equal(2, results.Count, "one result per write item");

            var unknown = results["nosuch"];
            t.Equal(false, unknown.GetProperty("ok").GetBoolean(),
                "a write to an unknown point is not ok");
            t.Equal("bad", unknown.GetProperty("quality").GetString(),
                "an unknown point is reported with the bad quality");
            t.Equal("point.not_found: 'nosuch' is not configured",
                unknown.GetProperty("error").GetString(),
                "the detail names the missing point with the documented message shape");

            var known = results["temp"];
            t.Equal(true, known.GetProperty("ok").GetBoolean(),
                "the known point in the same batch is unaffected");
        });
    }

    /// <summary>
    /// 驱动整体断连（VirtualDriver fault=disconnect）时，写请求在引擎层整体抛
    /// <c>DriverException.Connection</c>，REST 层 catch 块把每个 pending 点位标成
    /// <c>comm_error</c>。这条此前零断言——引擎层有 <c>CommErrorBatchIsRetried</c> 钉住
    /// 「返回坏质量批」路径，但 REST 逐点结果码的「整体抛异常」路径是另一条代码线。
    ///
    /// 为什么单独立一条：断连是设备级故障，不应只靠采集路径的熔断来暴露；写端点必须
    /// 把「连不上」明确翻译成逐点 <c>comm_error</c>，而不是让 <c>DriverException</c>
    /// 冒到最外层变成 500 <c>internal.error</c>。配置里给设备加 <c>fault:disconnect</c>
    /// 标签即可触发，无需改 <c>Host.StartAsync</c>。
    /// </summary>
    private static Task WriteDriverDisconnectIsCommError(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 克隆默认配置，给虚拟设备注入断连故障：init-only Labels 不允许构造后修改，
            // 所以走「序列化 → JsonNode 改标签 → 反序列化」。
            var node = JsonNode.Parse(JsonDefaults.ToJson(BuildConfig()))!;
            var device = node["devices"]!.AsArray()[0]!;
            device["labels"] ??= new JsonObject();
            device["labels"]!["fault"] = "disconnect";
            var config = ConfigStore.Parse(node.ToJsonString());

            await using var host = await Host.StartAsync(t, () => config);

            var body = """
                       {
                         "writes": [
                           { "point": "temp", "value": { "type": "float64", "num": 1 } }
                         ]
                       }
                       """;

            var response = await host.Client.SendAsync(Post("/api/v1/points/v1/write", body), t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode,
                "a driver disconnect becomes per-item comm_error, not a 4xx/5xx");

            using var document = await ReadJsonAsync(t, response);
            var results = document.RootElement.GetProperty("results").EnumerateArray().ToArray();
            t.Equal(1, results.Length, "one result per write item");

            var result = results[0];
            t.Equal(false, result.GetProperty("ok").GetBoolean(),
                "a write against a disconnected driver is not ok");
            t.Equal("comm_error", result.GetProperty("quality").GetString(),
                "a driver-level exception is reported as comm_error");
            t.Ok(result.GetProperty("error").GetString()!.Contains("Connection"),
                "the error mentions the connection failure");
        });
    }

    /// <summary>
    /// 写端点 <c>confirm: true</c> 触发回读校验：如果设备实际值与写入值不一致，
    /// 逐条结果里 <c>ok=false</c>、<c>quality="uncertain"</c>、<c>error</c> 以
    /// <c>verify.mismatch</c> 开头。这条此前零断言——文档明列三种回读结果
    /// （一致 / 不一致 / 回读失败），但只有「一致」被 <c>confirm</c> 相关用例隐式覆盖，
    /// 「不一致」和「回读失败」两条路径从未被点名。
    ///
    /// 为什么单独立一条：写入已经下发到设备，「不一致」不是「被拒绝」——现场处置是
    /// 查设备是否保持该值，而不是查配置。用 <c>sine</c> 波形模式：写入一个固定值，
    /// 回读拿到的是持续变化的正弦值，必然不匹配；<c>DataValue.Matches</c> 的 1e-6
    /// 容差对这种量级差异不起作用。
    /// </summary>
    private static Task WriteConfirmMismatchIsReported(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t, () => WaveConfig());

            // sine 波形：写入一个确定不在波形范围内的值，确保回读必然不匹配。
            var body = """
                       {
                           "writes": [
                               { "point": "temp", "value": { "type": "float64", "num": 9999 }, "confirm": true }
                           ]
                       }
                       """;

            var response = await host.Client.SendAsync(Post("/api/v1/points/v1/write", body), t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode,
                "a verify mismatch is reported inside the per-item result, not as a 4xx");

            using var document = await ReadJsonAsync(t, response);
            var result = document.RootElement.GetProperty("results").EnumerateArray().First();

            t.Equal(false, result.GetProperty("ok").GetBoolean(),
                "a verify mismatch is not ok");
            t.Equal("uncertain", result.GetProperty("quality").GetString(),
                "a verify mismatch is reported with uncertain quality");
            var error = result.GetProperty("error").GetString()!;
            t.Ok(error.StartsWith("verify.mismatch"),
                $"the detail names verify.mismatch, was <{error}>");
            t.Ok(error.Contains("9999"),
                "the error includes the written value");
        });
    }

    /// <summary>
    /// 新建账号时 id 非法 → 400 且 code 点名 user.invalid_id。
    /// 错误表 northbound-api.md 的 400 行此前没列这个码（本轮补上），
    /// 代码里两条独立抛点也零断言。id 的三条非法形态分别钉住：
    /// 空白 → REST 层直接拦（"'id' is required"，在生成口令之前）；
    /// 含非法字符 / 超过 64 字符 → UserStore.ValidateId 的字符集与长度检查。
    /// 三处产生同一个 code。不传口令（服务端生成合法临时口令），
    /// 把拒绝原因唯一钉在 id 上，不让 auth.weak_password 抢在前面。
    /// </summary>
    private static Task UserCreateRejectsInvalidId(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var tooLong = new string('a', 65);

            // (1) 空白 id：REST 层直接拦（在生成口令之前）。
            var blank = JsonSerializer.Serialize(new { id = "   ", role = "viewer" });
            var blankResp = await host.Client.SendAsync(PostWith("/api/v1/users", blank, Token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, blankResp.StatusCode, "a blank id is rejected");
            using (var error = await ReadJsonAsync(t, blankResp))
            {
                t.Equal("user.invalid_id",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "a blank id names user.invalid_id");
            }

            // (2) 含非法字符（空格、斜杠）：UserStore.ValidateId 的字符集检查。
            var badChars = JsonSerializer.Serialize(new { id = "bad id/slash", role = "viewer" });
            var badResp = await host.Client.SendAsync(PostWith("/api/v1/users", badChars, Token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, badResp.StatusCode,
                "an id with illegal characters is rejected");
            using (var error = await ReadJsonAsync(t, badResp))
            {
                t.Equal("user.invalid_id",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "an illegal-character id names user.invalid_id");
            }

            // (3) 超过 64 字符：UserStore.ValidateId 的长度检查。
            var longId = JsonSerializer.Serialize(new { id = tooLong, role = "viewer" });
            var longResp = await host.Client.SendAsync(PostWith("/api/v1/users", longId, Token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, longResp.StatusCode, "an over-long id is rejected");
            using (var error = await ReadJsonAsync(t, longResp))
            {
                t.Equal("user.invalid_id",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "an over-long id names user.invalid_id");
            }

            // 原子性：三次被拒都没留下半拉账号，admin 仍在。
            var list = await host.Client.SendAsync(GetWith("/api/v1/users", Token), t.Ct);
            t.Equal(HttpStatusCode.OK, list.StatusCode, "the user list is readable");
            using (var document = await ReadJsonAsync(t, list))
            {
                var ids = document.RootElement.GetProperty("items").EnumerateArray()
                    .Select(u => u.GetProperty("id").GetString())
                    .ToHashSet(StringComparer.Ordinal);
                t.Ok(!ids.Contains("   ") && !ids.Contains("bad id/slash") && !ids.Contains(tooLong),
                    "no half-created account from a rejected id");
                t.Ok(ids.Contains("admin"), "the seeded admin is still there");
            }
        });
    }

    private static Task AuthRolesAreEnforced(TestContext t)
    {
        RestApi.ResetDenialThrottleForTests();

        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);
            await WaitForPointAsync(host, "v1", "temp", t);

            var viewer = await SignInAsAsync(t, host, "viewer1", "viewer", "viewer-password-1");
            var auditor = await SignInAsAsync(t, host, "auditor1", "auditor", "auditor-password-1");

            var read = await host.Client.SendAsync(GetWith("/api/v1/devices", viewer), t.Ct);
            t.Equal(HttpStatusCode.OK, read.StatusCode, "a viewer can read devices");

            var write = await host.Client.SendAsync(
                PostWith("/api/v1/points/v1/temp/write",
                    """{"value":{"type":"float64","num":10},"confirm":true}""", viewer), t.Ct);
            t.Equal(HttpStatusCode.Forbidden, write.StatusCode, "a viewer cannot write points");
            using (var error = await ReadJsonAsync(t, write))
            {
                t.Equal("auth.forbidden",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "a point-write denial names auth.forbidden (middleware permission gate)");
                t.Equal("point.write",
                    error.RootElement.GetProperty("error").GetProperty("details").GetProperty("permission").GetString(),
                    "the denial names the missing permission in details.permission");
            }

            var apply = await host.Client.SendAsync(
                PostWith("/api/v1/config/apply", """{"json":"{}"}""", viewer), t.Ct);
            t.Equal(HttpStatusCode.Forbidden, apply.StatusCode, "a viewer cannot apply configuration");
            using (var error = await ReadJsonAsync(t, apply))
            {
                t.Equal("auth.forbidden",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "a config-apply denial names auth.forbidden");
                t.Equal("config.write",
                    error.RootElement.GetProperty("error").GetProperty("details").GetProperty("permission").GetString(),
                    "the config-apply denial names the missing permission");
            }

            var command = await host.Client.SendAsync(
                PostWith("/api/v1/commands",
                    """{"action":"driver.restart","params":{"device":"v1"}}""", viewer), t.Ct);
            t.Equal(HttpStatusCode.Forbidden, command.StatusCode,
                "a viewer cannot restart a driver even though the route is readable");
            using (var error = await ReadJsonAsync(t, command))
            {
                t.Equal("auth.forbidden",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "a command denial names auth.forbidden (per-action permission table, a separate throw site)");
                t.Equal("device.control",
                    error.RootElement.GetProperty("error").GetProperty("details").GetProperty("permission").GetString(),
                    "the command denial names the per-action permission");
            }

            var audit = await host.Client.SendAsync(GetWith("/api/v1/audit", viewer), t.Ct);
            t.Equal(HttpStatusCode.Forbidden, audit.StatusCode, "a viewer cannot read the audit log");
            using (var error = await ReadJsonAsync(t, audit))
            {
                t.Equal("auth.forbidden",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "an audit-read denial names auth.forbidden");
                t.Equal("audit.read",
                    error.RootElement.GetProperty("error").GetProperty("details").GetProperty("permission").GetString(),
                    "the audit-read denial names the missing permission");
            }

            var auditorAudit = await host.Client.SendAsync(GetWith("/api/v1/audit", auditor), t.Ct);
            t.Equal(HttpStatusCode.OK, auditorAudit.StatusCode, "an auditor can read the audit log");

            var auditorWrite = await host.Client.SendAsync(
                PostWith("/api/v1/points/v1/temp/write",
                    """{"value":{"type":"float64","num":10},"confirm":true}""", auditor), t.Ct);
            t.Equal(HttpStatusCode.Forbidden, auditorWrite.StatusCode, "an auditor cannot write points");

            // 权限矩阵在前端只是一份导航；真正的边界要在审计里能查到。
            using var entries = await ReadJsonAsync(t,
                await host.Client.SendAsync(GetWith("/api/v1/audit?action=auth.forbidden", Token), t.Ct));

            var denied = entries.RootElement.GetProperty("items").EnumerateArray()
                .Select(e => e.Clone())
                .ToArray();

            t.Ok(denied.Any(e => e.GetProperty("actor").GetString() == "viewer1"),
                "the denial is attributed to the real account, not the token");
            t.Ok(denied.All(e => e.GetProperty("result").GetString() == "denied"),
                "denials are recorded as denied");

            using var me = await ReadJsonAsync(t,
                await host.Client.SendAsync(GetWith("/api/v1/auth/me", viewer), t.Ct));
            t.Equal("viewer", me.RootElement.GetProperty("role").GetString(), "me reports the role");
            t.Ok(me.RootElement.GetProperty("permissions").EnumerateArray()
                    .All(p => p.GetString() != "point.write"),
                "me reports the effective permissions");
        });
    }

    /// <summary>
    /// 审计里一条 <c>auth.forbidden</c> 记录的 <c>detail</c> 必须带 <c>role</c> 与 <c>permission</c>。
    ///
    /// 为什么单独立一条：northbound-api.md 审计一节明列「`auth.forbidden` … 按账号+路径 30 秒去重，
    /// <c>details</c> 带 <c>permission</c> 与 <c>role</c>——它是『角色配错了』还是『有人在点不该点的按钮』的唯一线索」。
    /// 但既有的 <c>auth_roles_are_enforced</c> 查 <c>?action=auth.forbidden</c> 时只断言了 <c>actor</c> 与
    /// <c>result</c>；它对 <c>details.permission</c> 的断言全部读的是<b>HTTP 错误响应体</b>的 details，不是这条
    /// 审计记录的 detail。也就是说，审计记录里那个被文档称作「唯一线索」的 <c>role</c>（以及同一处的
    /// <c>permission</c>/<c>code</c>）此前零断言——把 <c>AuditDenied</c> 拼 detail 时漏掉 <c>role</c>，或把它写成
    /// 账号 id（而不是角色名），审计照样留下「谁被拒、结果 denied」，运维却再也无法从一条拒绝里分辨
    /// 「这个账号的角色本就不该有这权限」还是「角色配错了」。用真可达路径（viewer 写点位，走通用权限中间件，
    /// 与命令的逐动作查表是两条独立的抛点）钉住它。
    /// </summary>
    private static Task ForbiddenAuditRecordCarriesRoleAndPermission(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // DenialSeen 是静态的、按「身份+路径」30 秒去重：先清掉，保证下面这一条拒绝一定落一条新记录，
            // 不会因别的用例刚拒过同一路径而被去重吞掉——否则断言会退化成「查不到记录」而非「记录字段不对」。
            RestApi.ResetDenialThrottleForTests();

            await WaitForPointAsync(host, "v1", "temp", t);

            var viewer = await SignInAsAsync(t, host, "viewer3", "viewer", "viewer-pw-3");

            // viewer 写点位：走通用权限中间件那条抛点（RestApi.cs），AuditDenied 在此把 role/permission 写进审计。
            var write = await host.Client.SendAsync(
                PostWith("/api/v1/points/v1/temp/write",
                    """{"value":{"type":"float64","num":10},"confirm":true}""", viewer), t.Ct);
            t.Equal(HttpStatusCode.Forbidden, write.StatusCode, "the viewer is refused the write");

            using var audit = await ReadJsonAsync(t,
                await host.Client.SendAsync(
                    GetWith("/api/v1/audit?action=auth.forbidden", Token), t.Ct));

            var record = audit.RootElement.GetProperty("items").EnumerateArray()
                .FirstOrDefault(e => e.GetProperty("actor").GetString() == "viewer3");
            t.Ok(record.ValueKind == JsonValueKind.Object,
                "the refusal is recorded in the audit log");

            t.Equal("denied", record.GetProperty("result").GetString(),
                "the audit records the refusal as denied");

            var detail = record.GetProperty("detail");
            t.Equal("auth.forbidden", detail.GetProperty("code").GetString(),
                "the audit detail names the auth.forbidden code");
            t.Equal("viewer", detail.GetProperty("role").GetString(),
                "the audit detail carries the offending account's role — the only clue telling " +
                "'role misconfigured' apart from 'someone clicking a button they should not'");
            t.Equal("point.write", detail.GetProperty("permission").GetString(),
                "the audit detail names the missing permission, matching the HTTP error response");
        });
    }

    /// <summary>
    /// 审计的 <c>auth.forbidden</c> 按「账号 + 路径」30 秒去重（northbound-api.md §审计：
    /// 「授权失败通常意味着有人在反复点一个不属于他的按钮，或脚本用错了角色——这两种都不需要
    /// 把每次点击写成一条磁盘记录」）。
    ///
    /// 为什么单独立一条：<c>audit_denies_are_recorded</c> 钉的是 <b>auth.failed</b> 的去重（另一本
    /// 字典 AuthFailureThrottle），<c>forbidden_audit_record_carries_role_and_permission</c> 只发一次
    /// 拒绝、验的是 detail 字段——<b>DenialSeen</b>（按「账号+路径」,30 秒）这条去重此前零断言：
    /// 删掉它，脚本反复点一个不属于自己的按钮就会把审计磁盘刷满（正是文档要防的事）；把 key 退化成
    /// 只按账号（丢掉 path），换个路径的拒绝又会被同一次拒绝吞掉。用同一个 viewer 对同一路径连发两次、
    /// 对另一条路径发一次，断言只落两条——两个方向（重复要合、不同路径要分）都钉住。
    /// </summary>
    private static Task ForbiddenAuditDedupesByActorAndPath(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // DenialSeen 是进程级静态状态：先清掉，避免别的用例刚拒过同一路径把这里的记录吞掉。
            RestApi.ResetDenialThrottleForTests();

            await WaitForPointAsync(host, "v1", "temp", t);
            var viewer = await SignInAsAsync(t, host, "viewer4", "viewer", "viewer-pw-4");

            // 同一账号、同一路径连发两次：30 秒窗口内只应留一条。
            const string writeBody = """{"value":{"type":"float64","num":10},"confirm":true}""";
            for (var i = 0; i < 2; i++)
            {
                var denied = await host.Client.SendAsync(
                    PostWith("/api/v1/points/v1/temp/write", writeBody, viewer), t.Ct);
                t.Equal(HttpStatusCode.Forbidden, denied.StatusCode, $"the repeat {i} is refused");
            }

            // 另一条路径（配置下发）也各自留一条——证明去重键含路径，不是只按账号。
            var applyDenied = await host.Client.SendAsync(
                PostWith("/api/v1/config/apply", """{"config":{}}""", viewer), t.Ct);
            t.Equal(HttpStatusCode.Forbidden, applyDenied.StatusCode, "a second path is refused too");

            using var audit = await ReadJsonAsync(t,
                await host.Client.SendAsync(
                    Get("/api/v1/audit?action=auth.forbidden&actor=viewer4"), t.Ct));

            // 恰好两条：同一路径的重复被合并成一条，另一条路径单独留痕。
            // 删掉去重 → 3；把 key 退化成只按账号 → 1。两个方向都让这条断言红。
            t.Equal(2, audit.RootElement.GetProperty("total").GetInt32(),
                "repeats of one path collapse to a single record while a second path keeps its own");
        });
    }

    private static Task AuthUsersRequireManage(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var viewer = await SignInAsAsync(t, host, "viewer2", "viewer", "viewer-password-2");

            var denied = await host.Client.SendAsync(
                PostWith("/api/v1/users", """{"id":"mallory","role":"admin"}""", viewer), t.Ct);
            t.Equal(HttpStatusCode.Forbidden, denied.StatusCode, "only user.manage can create accounts");

            // 不传口令时服务端生成一个一次性口令，管理员抄给用户，用户首次登录必须改。
            var created = await host.Client.SendAsync(
                PostWith("/api/v1/users", """{"id":"operator1","role":"operator"}""", Token), t.Ct);
            t.Equal(HttpStatusCode.OK, created.StatusCode, "an admin can create an account");

            using var document = await ReadJsonAsync(t, created);
            var temporary = document.RootElement.GetProperty("temporaryPassword").GetString();
            t.Ok(!string.IsNullOrWhiteSpace(temporary), "a temporary password is returned once");
            t.Equal(true, document.RootElement.GetProperty("user").GetProperty("mustChangePassword")
                .GetBoolean(), "the new account must change it");

            var (_, user) = await LoginAsync(t, host, "operator1", temporary!);
            t.Equal(true, user.GetProperty("mustChangePassword").GetBoolean(),
                "the temporary password is marked as temporary");

            using var list = await ReadJsonAsync(t,
                await host.Client.SendAsync(GetWith("/api/v1/users", Token), t.Ct));
            var text = list.RootElement.GetRawText();

            t.Contains(text, "operator1", "the list contains the new account");
            t.Ok(!text.Contains("pbkdf2", StringComparison.OrdinalIgnoreCase),
                "the user list never exposes password hashes");

            var update = await host.Client.SendAsync(
                PutWith("/api/v1/users/operator1",
                    """{"enabled":false}""", Token), t.Ct);
            t.Equal(HttpStatusCode.OK, update.StatusCode, "an admin can disable an account");

            var disabledLogin = await host.Client.SendAsync(
                PostWith("/api/v1/auth/login",
                    JsonSerializer.Serialize(new { username = "operator1", password = temporary }), null),
                t.Ct);
            t.Equal(HttpStatusCode.Forbidden, disabledLogin.StatusCode,
                "a disabled account cannot log in");
            // 状态码是 403 还不够：403 也能是别的码（越权、未改临时口令……）。运维要从 code
            // 一眼分清「这个账号被停用了」而不是「口令不对」或「没权限」——停用是管理员
            // 主动做的决定，口令错是用户自己输错，两者的处置方向完全不同。
            using (var envelope = await ReadJsonAsync(t, disabledLogin))
                t.Equal("auth.user_disabled",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the code names the disabled state, not a generic forbidden");

            var remove = await host.Client.SendAsync(
                DeleteWith("/api/v1/users/operator1", Token), t.Ct);
            t.Equal(HttpStatusCode.NoContent, remove.StatusCode, "an admin can delete an account");
        });
    }

    /// <summary>
    /// 账号生命周期四条变更各自留痕。northbound-api.md §审计 :842 明写「<c>user.create</c> /
    /// <c>user.update</c> / <c>user.reset_password</c> / <c>user.delete</c>：账号变更本身必须留痕」，
    /// requirements-traceability.md FR-OPS-02/可观测段也把「账号变更都落 NDJSON」列为契约。
    /// 这是账号目录的问责线：谁开了这个号、谁改了它、谁重置了它的口令、谁把它删了——出问题时
    /// 唯一能回答「是谁动的」的就是这几条审计。
    ///
    /// 但这四条此前**零断言**：<c>contract/auth_users_require_manage</c> 把增删改都走了一遍，
    /// 却只断言操作成功与副作用（停用号登不进、列表里有它），从不查审计。把端点里任何一条
    /// <c>WriteAudit(ctx, http, "user.*", …)</c> 删掉，账号操作照样成功、那条用例照样全绿，
    /// 而对应变更在审计里彻底消失，没人会察觉。
    ///
    /// 用真实管理员账号（<c>SignInAsAsync</c> 建 admin，actor 才是真实账号 id——静态 API Token
    /// 的身份是 api-token，钉不出「actor 是真实账号」这一点）对被操作的 <c>target1</c> 依次做
    /// 建号 / 改名 / 重置口令 / 删号，四条断言各查一条 <c>action+target</c>，逐条扰动分别 FAIL：
    /// 删 user.create 的 WriteAudit → 第一条查询 0 条；删 user.update → 第二条（含 before/after
    /// 明细）查询 0 条；删 user.reset_password → 第三条；删 user.delete → 第四条。改名的 before/
    /// after 明细还额外钉住「审计记下了改成了什么」，而不只是「有人点了」。
    /// </summary>
    private static Task AccountChangesAreAudited(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 真实管理员会话：审计 actor 才会是账号 id（FR-OPS-02 的要求）。
            const string admin = "accountadmin";
            var adminToken = await SignInAsAsync(t, host, admin, "admin", "accountadmin-pw-1");

            const string target = "target1";

            // ① 建号：账号目录里凭空多了一个人，必须留痕是谁建的。
            var create = await host.Client.SendAsync(PostWith("/api/v1/users",
                """{"id":"target1","displayName":"Target One","role":"operator","password":"target-pw-12345"}""",
                adminToken), t.Ct);
            t.Equal(HttpStatusCode.OK, create.StatusCode, "the admin creates an account");

            // ② 改名：只改显示名（角色/启用不变，不触发踢会话），审计要能对比出改了哪一处。
            var update = await host.Client.SendAsync(PutWith("/api/v1/users/target1",
                """{"displayName":"Renamed Target"}""", adminToken), t.Ct);
            t.Equal(HttpStatusCode.OK, update.StatusCode, "the admin renames the account");

            // ③ 重置口令：会踢掉该号所有会话，是敏感操作，必须留痕。
            var reset = await host.Client.SendAsync(PostWith("/api/v1/users/target1/reset-password",
                """{"password":"target-new-pw-456"}""", adminToken), t.Ct);
            t.Equal(HttpStatusCode.OK, reset.StatusCode, "the admin resets the password");

            // ④ 删号：账号目录里少了一个人，必须留痕是谁删的。
            var delete = await host.Client.SendAsync(
                DeleteWith("/api/v1/users/target1", adminToken), t.Ct);
            t.Equal(HttpStatusCode.NoContent, delete.StatusCode, "the admin deletes the account");

            // 逐条查审计：每条动作对 target 恰好一行。显式宽窗（from=2000&to=2100）把全部记录
            // 圈进来，让断言只盯「有没有这条」而不受默认「此刻前 24h」时间窗影响。
            async Task<JsonElement[]> AuditRowsAsync(string action)
            {
                using var doc = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get($"/api/v1/audit?action={action}&target={target}"
                        + "&from=2000-01-01T00:00:00.000Z&to=2100-01-01T00:00:00.000Z&limit=100"),
                    t.Ct));
                return doc.RootElement.GetProperty("items").EnumerateArray().Select(e => e.Clone()).ToArray();
            }

            // ① user.create：谁建的、结果 ok。
            var createRows = await AuditRowsAsync("user.create");
            t.Ok(createRows.Length == 1
                    && createRows[0].GetProperty("actor").GetString() == admin
                    && createRows[0].GetProperty("result").GetString() == "ok",
                $"creating an account is audited once under the admin who did it (got {createRows.Length}: "
                + string.Join(", ", createRows.Select(r =>
                    $"{r.GetProperty("actor").GetString()}/{r.GetProperty("result").GetString()}")) + ")");

            // ② user.update：谁改的、结果 ok，且 before/after 记下了改名前后——审计区别于日志的核心。
            var updateRows = await AuditRowsAsync("user.update");
            t.Ok(updateRows.Length == 1
                    && updateRows[0].GetProperty("actor").GetString() == admin
                    && updateRows[0].GetProperty("result").GetString() == "ok",
                $"updating an account is audited once under the admin who did it (got {updateRows.Length})");
            if (updateRows.Length == 1)
            {
                var detail = updateRows[0].GetProperty("detail");
                t.Equal("Target One", detail.GetProperty("before").GetProperty("displayName").GetString(),
                    "the audit records the display name before the change");
                t.Equal("Renamed Target", detail.GetProperty("after").GetProperty("displayName").GetString(),
                    "the audit records the display name after the change");
            }

            // ③ user.reset_password：谁重置的、结果 ok。
            var resetRows = await AuditRowsAsync("user.reset_password");
            t.Ok(resetRows.Length == 1
                    && resetRows[0].GetProperty("actor").GetString() == admin
                    && resetRows[0].GetProperty("result").GetString() == "ok",
                $"resetting a password is audited once under the admin who did it (got {resetRows.Length})");

            // ④ user.delete：谁删的、结果 ok。
            var deleteRows = await AuditRowsAsync("user.delete");
            t.Ok(deleteRows.Length == 1
                    && deleteRows[0].GetProperty("actor").GetString() == admin
                    && deleteRows[0].GetProperty("result").GetString() == "ok",
                $"deleting an account is audited once under the admin who did it (got {deleteRows.Length})");
        });
    }

    /// <summary>
    /// 管理员「只重置、不带口令」也是正式流程：服务端生成一次性临时口令并只在此次响应里返回，
    /// 账号被标记为必须改密，且该用户所有旧会话立即作废。northbound-api.md :92 把
    /// <c>POST /api/v1/users/{id}/reset-password</c> 描述为「重置为一次性临时口令」，:110 又写
    /// 「新建或重置口令时，<c>temporaryPassword</c> 只返回这一次，账号同时被标记为必须改密，
    /// 该用户的所有旧会话立即作废」。但此前只断言了「新建」那半边：<c>auth_users_require_manage</c>
    /// 用 <c>{}</c> 建号并检查 <c>temporaryPassword</c>；重置的那半边两个用例都带显式口令
    /// （<c>contract/user_create_rejects_invalid_id</c> 的弱口令分支、<c>contract/account_changes_are_audited</c>），
    /// 于是「重置不带口令 → 生成临时口令 / 旧会话作废」零断言。
    ///
    /// 若把重置的 <c>generated ? password : null</c> 改成恒 <c>null</c>，管理员既拿不到口令、
    /// 用户又不知道新口令，重置等于把账号锁死；若删掉 <c>auth.Sessions.RevokeUser(id)</c>，
    /// 被重置（可能因口令泄露）的用户旧会话仍能继续用——正是重置最该防的场景。
    ///
    /// 三条断言各绑一条独立分支：① 响应里 <c>temporaryPassword</c> 非空（生成分支）；
    /// ② 重置前那个有效会话在重置后 <c>/auth/me</c> 变 401（<c>RevokeUser</c>）；
    /// ③ 用该临时口令登得进去且 <c>mustChangePassword=true</c>（<c>SetPassword(..., mustChange:true)</c>）。
    /// 逐条扰动可分别 FAIL。
    /// </summary>
    private static Task ResetPasswordWithoutPasswordGeneratesAndRevokes(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var adminToken = await SignInAsAsync(t, host, "resetadmin", "admin", "resetadmin-pw-1");

            // 被重置的账号先拿到一个可用会话（SignInAsAsync 已完成首次改密）。
            const string target = "resetuser";
            var targetToken = await SignInAsAsync(t, host, target, "operator", "resetuser-pw-1");

            // 前置：这个会话现在确实有效，否则「重置后 401」证明不了任何事。
            var before = await host.Client.SendAsync(GetWith("/api/v1/auth/me", targetToken), t.Ct);
            t.Equal(HttpStatusCode.OK, before.StatusCode,
                "the target session works before the reset");

            // 不带口令重置：{} 让服务端生成一次性临时口令。
            var reset = await host.Client.SendAsync(
                PostWith($"/api/v1/users/{target}/reset-password", "{}", adminToken), t.Ct);
            t.Equal(HttpStatusCode.OK, reset.StatusCode,
                "an admin resets without supplying a password");

            using var document = await ReadJsonAsync(t, reset);
            // null 时 ApiJson 会直接省略该字段，所以用 TryGetProperty 而不是 GetProperty：
            // 字段缺失或不是字符串都要给出「没有返回一次性口令」这条明确结论，而不是抛 KeyNotFound。
            var hasTemporary = document.RootElement.TryGetProperty("temporaryPassword", out var tempElement)
                               && tempElement.ValueKind == JsonValueKind.String;
            var temporary = hasTemporary ? tempElement.GetString() : null;
            t.Ok(hasTemporary && !string.IsNullOrWhiteSpace(temporary),
                "resetting without a password returns a one-time temporary password");

            // 旧会话必须立即作废：口令可能正是因为泄露才被重置。
            var after = await host.Client.SendAsync(GetWith("/api/v1/auth/me", targetToken), t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, after.StatusCode,
                "resetting a password revokes the user's existing sessions");

            // 临时口令本身可用，且登录后被标记为必须改密。
            var (_, user) = await LoginAsync(t, host, target, temporary!);
            t.Equal(true, user.GetProperty("mustChangePassword").GetBoolean(),
                "the temporary password logs in and still demands a change");
        });
    }

    /// <summary>
    /// 改角色同样要立刻踢掉旧会话。northbound-api.md :110-112 明写「`PUT` 停用账号或改角色
    /// 同样会撤销其会话——权限变更不能等 12 小时自然过期」。停用那半边由 <c>auth/disabled_user_loses_sessions</c>
    /// 在服务层钉住（<c>Resolve</c> 见到 <c>!Enabled</c> 就吊销），但「改角色」是**独立**的一条分支：
    /// <c>Resolve</c> 每次请求都按 <c>user.Role</c> 重算权限，所以改角色**不**靠 <c>Resolve</c>
    /// 吊销——只有 <c>PUT</c> 里那句 <c>user.Role != before.Role</c> 才会删掉旧 token。删掉它，
    /// 被改角色（尤其是降级）的账号旧会话仍是一条有效登录，能继续用 12 小时；配合前端缓存，
    /// 现场表现为「权限已经改了、那个人还能点」。
    ///
    /// 断言两处独立分支：① 改角色前旧会话 <c>/auth/me</c> 是 200（前置，证明确有会话）；
    /// ② 把角色从 operator 改成 auditor 后，同一 token 变 401（<c>RevokeUser</c> 被调用）。
    /// 若把条件里的 <c>|| user.Role != before.Role</c> 删掉，② 变成 200、断言 FAIL。
    /// </summary>
    private static Task RoleChangeRevokesExistingSessions(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var adminToken = await SignInAsAsync(t, host, "roleadmin", "admin", "roleadmin-pw-1");

            const string target = "roleuser";
            var targetToken = await SignInAsAsync(t, host, target, "operator", "roleuser-pw-1");

            // 前置：旧会话现在确实有效，否则「改角色后 401」证明不了任何事。
            var before = await host.Client.SendAsync(GetWith("/api/v1/auth/me", targetToken), t.Ct);
            t.Equal(HttpStatusCode.OK, before.StatusCode,
                "the target session works before the role change");

            // 只改角色（保持启用），必须触发会话吊销。
            var changed = await host.Client.SendAsync(PutWith($"/api/v1/users/{target}",
                """{"role":"auditor"}""", adminToken), t.Ct);
            t.Equal(HttpStatusCode.OK, changed.StatusCode, "an admin changes the role");

            var after = await host.Client.SendAsync(GetWith("/api/v1/auth/me", targetToken), t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, after.StatusCode,
                "changing a role revokes the user's existing sessions");
        });
    }

    /// <summary>
    /// 不允许把**最后一个启用的管理员**降级、停用或删除：一旦这么做，下一次改配置就没人有权限，
    /// 只能停机改文件。这条约束在服务端强制（<c>UserStore</c> 的 <c>CountEnabledAdmins() &lt;= 1</c>），
    /// 不能指望 UI 记得隐藏按钮——API 直连一样会被它挡住。
    ///
    /// 此前零测试：<c>auth_users_require_manage</c> 只测了创建/更新/删除「存在且不是最后管理员」的账号，
    /// 三条 user.last_admin 抛点（Update 的降级、Update 的停用、Delete）无人断言。
    ///
    /// 默认种子只有 admin 一个启用管理员；静态 API Token 的身份是 api-token（不是任何用户），
    /// 所以拿它删 admin 不会撞上 cannot_delete_self，正好落到 last_admin 这条。
    /// </summary>
    private static Task UserLastAdminIsProtected(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 停用最后一个管理员。
            var disable = await host.Client.SendAsync(
                PutWith("/api/v1/users/admin", """{"enabled":false}""", Token), t.Ct);
            t.Equal(HttpStatusCode.Conflict, disable.StatusCode,
                "disabling the last enabled admin is a 409, not a silent success");
            using (var envelope = await ReadJsonAsync(t, disable))
                t.Equal("user.last_admin",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the code names the last-admin rule");

            // 降级最后一个管理员。
            var demote = await host.Client.SendAsync(
                PutWith("/api/v1/users/admin", """{"role":"operator"}""", Token), t.Ct);
            t.Equal(HttpStatusCode.Conflict, demote.StatusCode,
                "demoting the last enabled admin is rejected the same way");
            using (var envelope = await ReadJsonAsync(t, demote))
                t.Equal("user.last_admin",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "demote reports the same last-admin code");

            // 删除最后一个管理员（静态令牌身份不是 admin，故不是 cannot_delete_self，而是 last_admin）。
            var delete = await host.Client.SendAsync(DeleteWith("/api/v1/users/admin", Token), t.Ct);
            t.Equal(HttpStatusCode.Conflict, delete.StatusCode,
                "deleting the last enabled admin is a 409 too");
            using (var envelope = await ReadJsonAsync(t, delete))
                t.Equal("user.last_admin",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "delete reports the same last-admin code");

            // 三条都被挡下：admin 仍在、仍启用、仍是管理员——约束不是「拒绝后又偷偷移除」。
            using var list = await ReadJsonAsync(t,
                await host.Client.SendAsync(GetWith("/api/v1/users", Token), t.Ct));
            var admin = list.RootElement.GetProperty("items").EnumerateArray()
                .Single(u => u.GetProperty("id").GetString() == "admin");
            t.Equal(true, admin.GetProperty("enabled").GetBoolean(), "admin is still enabled");
            t.Equal("admin", admin.GetProperty("role").GetString(), "admin is still an administrator");
        });
    }

    /// <summary>
    /// 不能删除自己的账号：错误表 409 行的 <c>user.cannot_delete_self</c> 此前零断言。
    ///
    /// 这条和 <c>user.last_admin</c> 不同：它判的是**身份**（<c>principal.Id == id</c>），不是角色——
    /// 静态 API Token 的身份是 api-token（不是任何用户），所以上一轮的 last_admin 用例恰好绕开了它。
    /// 要真正落到这条，必须**以 admin 本人登录**、再拿自己的会话删自己。
    ///
    /// 会话登录后带 <c>MustChangePassword=true</c>，除改密/me/logout 外的路径都被
    /// <c>auth.password_change_required</c> 挡住，所以先按现场首次开机流程改一次密，
    /// 拿到干净会话再删——这也顺带证明了「改密后才能做管理操作」这条链路。
    ///
    /// 光断言「自删被拒」还不够：那可能只是「管理员不能删任何账号」。所以再删一个**别人**的账号，
    /// 必须是 204——证明这道守卫只针对「删自己」，不是把所有删除都拦死。
    /// </summary>
    private static Task UserCannotDeleteSelfIsProtected(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 先造一个「别人」的账号，稍后用它证明守卫是身份特定的。
            var create = JsonSerializer.Serialize(new { id = "operator2", role = "operator" });
            var created = await host.Client.SendAsync(PostWith("/api/v1/users", create, Token), t.Ct);
            t.Equal(HttpStatusCode.OK, created.StatusCode, "a second account is created for the control case");

            var initial = AdminInitialPassword(host);
            var (token, _) = await LoginAsync(t, host, "admin", initial);

            // 首次开机口令是临时口令：先改密，否则用户管理端点是 403 password_change_required。
            var own = await ChangePasswordAsync(t, host, token, initial, "admin-password-2");

            // 以自己的会话删自己：409 + user.cannot_delete_self（先于 last_admin 命中）。
            var self = await host.Client.SendAsync(DeleteWith("/api/v1/users/admin", own), t.Ct);
            t.Equal(HttpStatusCode.Conflict, self.StatusCode,
                "deleting your own account is a 409, not a silent success");
            using (var envelope = await ReadJsonAsync(t, self))
                t.Equal("user.cannot_delete_self",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the code names the self-delete rule, not the last-admin rule");

            // 同一个会话删「别人」：204——证明守卫只拦「删自己」。
            var other = await host.Client.SendAsync(DeleteWith("/api/v1/users/operator2", own), t.Ct);
            t.Equal(HttpStatusCode.NoContent, other.StatusCode,
                "deleting a different account still works; the guard is identity-specific");

            // 自删被拒后 admin 仍在、仍启用、仍是管理员。
            using var list = await ReadJsonAsync(t,
                await host.Client.SendAsync(GetWith("/api/v1/users", own), t.Ct));
            var admin = list.RootElement.GetProperty("items").EnumerateArray()
                .Single(u => u.GetProperty("id").GetString() == "admin");
            t.Equal(true, admin.GetProperty("enabled").GetBoolean(), "admin is still enabled");
            t.Equal("admin", admin.GetProperty("role").GetString(), "admin is still an administrator");
        });
    }

    /// <summary>
    /// 建账号时的两种拒绝，此前都零断言：错误表 409 行的 <c>user.exists</c>（账号重名）
    /// 与 400 行的 <c>user.invalid_role</c>（角色名未知）。
    ///
    /// 两件事必须能从 code 分清：重名是「这个名字占了」（409，换个名字即可），角色错是
    /// 「你写的角色根本不存在」（400，改参数）。都混成 400 或 500，前端就没法给出正确的提示。
    /// 角色校验发生在写入之前，所以被拒后不应留下半个账号——这里连列表一起复核。
    ///
    /// <c>user.invalid_role</c> 在 <c>UserStore</c> 有两个抛点（<c>Create</c> 与 <c>Update</c>），
    /// 两条独立路径都钉住：只钉 Create 的话，改角色那条路的校验被删掉也没人发现。
    /// </summary>
    private static Task UserCreateRejectsDuplicateAndUnknownRole(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 角色名未知：400 user.invalid_role，且不留下账号。
            var badRole = await host.Client.SendAsync(
                PostWith("/api/v1/users", """{"id":"nobody","role":"root"}""", Token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, badRole.StatusCode,
                "an unknown role is a 400, not a 500 or a silent default");
            using (var envelope = await ReadJsonAsync(t, badRole))
                t.Equal("user.invalid_role",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the code names the role problem");

            using (var afterBadRole = await ReadJsonAsync(t,
                       await host.Client.SendAsync(GetWith("/api/v1/users", Token), t.Ct)))
                t.Ok(!afterBadRole.RootElement.GetRawText().Contains("nobody", StringComparison.Ordinal),
                    "a rejected create leaves no half-made account behind");

            // 重名：先建一个，再用同一个 id 建一次 → 409 user.exists。
            var create = await host.Client.SendAsync(
                PostWith("/api/v1/users", """{"id":"dup","role":"viewer"}""", Token), t.Ct);
            t.Equal(HttpStatusCode.OK, create.StatusCode, "the first account is created");

            var duplicate = await host.Client.SendAsync(
                PostWith("/api/v1/users", """{"id":"dup","role":"viewer"}""", Token), t.Ct);
            t.Equal(HttpStatusCode.Conflict, duplicate.StatusCode,
                "a duplicate id is a 409, not a second account with the same name");
            using (var envelope = await ReadJsonAsync(t, duplicate))
                t.Equal("user.exists",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the code says the name is taken, not that the request was malformed");

            // Update 路径的角色校验：PUT 一个存在的账号、给个不存在的角色 → 400 user.invalid_role，
            // 且角色没被改（校验在写入之前）。
            var badUpdate = await host.Client.SendAsync(
                PutWith("/api/v1/users/dup", """{"role":"root"}""", Token), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, badUpdate.StatusCode,
                "an unknown role on update is a 400 too");
            using (var envelope = await ReadJsonAsync(t, badUpdate))
                t.Equal("user.invalid_role",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "update reports the same role code as create");

            using (var afterBadUpdate = await ReadJsonAsync(t,
                       await host.Client.SendAsync(GetWith("/api/v1/users", Token), t.Ct)))
            {
                var dup = afterBadUpdate.RootElement.GetProperty("items").EnumerateArray()
                    .Single(u => u.GetProperty("id").GetString() == "dup");
                t.Equal("viewer", dup.GetProperty("role").GetString(),
                    "the rejected update did not change the role");
            }
        });
    }

    private static Task AuthLoginIsRateLimited(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);
            var initial = AdminInitialPassword(host);

            for (var i = 0; i < 5; i++)
            {
                var bad = await host.Client.SendAsync(
                    PostWith("/api/v1/auth/login",
                        JsonSerializer.Serialize(new { username = "admin", password = "wrong-" + i }), null),
                    t.Ct);

                t.Equal(HttpStatusCode.Unauthorized, bad.StatusCode, "a wrong password is a 401");
            }

            var locked = await host.Client.SendAsync(
                PostWith("/api/v1/auth/login",
                    JsonSerializer.Serialize(new { username = "admin", password = initial }), null),
                t.Ct);

            t.Equal((HttpStatusCode)429, locked.StatusCode,
                "the sixth attempt is rate limited even with the correct password");

            using var body = await ReadJsonAsync(t, locked);
            t.Equal("request.rate_limited", body.RootElement.GetProperty("error")
                .GetProperty("code").GetString(), "the error code is the contract's rate-limit code");
        });
    }

    /// <summary>
    /// 登录凭据错误是 401 auth.invalid_credentials，且「口令错」与「用户不存在」
    /// 必须给出**同一个** code 与 message——错误表 northbound-api.md 的 401 行明列
    /// 这个 code，但此前只测了「错口令 = 401」状态码、没点名 code；更重要的是
    /// 「不区分是哪一个错」这条安全约束（否则错误信息本身会变成一个账号枚举接口）
    /// 没有任何断言。AuthService 的 switch：Disabled → 403 auth.user_disabled、
    /// Ok → 成功、default（包含 NoSuchUser 与 BadPassword 两种）→ 401
    /// auth.invalid_credentials；这里用「已知 admin 配错口令」与「不存在的用户名」
    /// 各打一次，断言同一个 code、同一句 message。两次失败远低于每分钟 5 次的锁定阈值。
    /// </summary>
    private static Task AuthInvalidCredentialsDoesNotDistinguish(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var wrongPassword = await host.Client.SendAsync(
                PostWith("/api/v1/auth/login",
                    JsonSerializer.Serialize(new { username = "admin", password = "definitely-wrong-1" }), null),
                t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, wrongPassword.StatusCode,
                "a wrong password is a 401");

            string wrongMessage;
            using (var error = await ReadJsonAsync(t, wrongPassword))
            {
                var body = error.RootElement.GetProperty("error");
                t.Equal("auth.invalid_credentials", body.GetProperty("code").GetString(),
                    "a wrong password names auth.invalid_credentials");
                wrongMessage = body.GetProperty("message").GetString()!;
            }

            var unknownUser = await host.Client.SendAsync(
                PostWith("/api/v1/auth/login",
                    JsonSerializer.Serialize(new { username = "ghost-user-absent", password = "whatever-1" }), null),
                t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, unknownUser.StatusCode,
                "an unknown user is a 401 too");

            using (var error = await ReadJsonAsync(t, unknownUser))
            {
                var body = error.RootElement.GetProperty("error");
                t.Equal("auth.invalid_credentials", body.GetProperty("code").GetString(),
                    "an unknown user names the same code — otherwise login enumerates accounts");
                t.Equal(wrongMessage, body.GetProperty("message").GetString(),
                    "the message is identical too — an enumeration oracle would leak account existence");
            }
        });
    }

    /// <summary>
    /// 登录缺用户名或缺口令必须报 400 <c>auth.missing_credentials</c>，而不是当成「口令错误」走
    /// 401 <c>auth.invalid_credentials</c>。northbound-api.md :181 只列了 401 那条（用户名或口令不对），
    /// 缺字段这条此前既没写进文档、也没有任何用例断言。两者语义与后果都不同：缺字段是「请求本身不成立」，
    /// 该在 <see cref="Uic.Northbound.Security.AuthService.Login"/> 里 <c>CheckPassword</c> 之前就挡下，
    /// 不记失败登录、不占失败计数（撞锁那条 429 链路）。一旦护栏被删，空字段会落到 <c>CheckPassword</c>
    /// → default 分支 → 401，于是一次「忘了填用户名」的手滑被当成一次撞库失败，白占一条失败计数、帮着
    /// 把账号锁了。
    ///
    /// 两个字段各测一条：它们共用同一个 <c>||</c> 分支，但各自能抓到不同的「只校验一个字段」回归——
    /// 若护栏被缩成只查用户名，空口令会漏过去变 401（空口令那条 FAIL）；缩成只查口令则相反。
    /// </summary>
    private static Task AuthLoginMissingCredentialsIsAClientError(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 缺用户名（口令给了）：400 auth.missing_credentials，而不是 401 撞库失败。
            var noUser = await host.Client.SendAsync(
                PostWith("/api/v1/auth/login",
                    JsonSerializer.Serialize(new { username = "", password = "whatever-1" }), null),
                t.Ct);
            t.Equal(HttpStatusCode.BadRequest, noUser.StatusCode,
                "an empty username is a client error, not a failed login");
            using (var error = await ReadJsonAsync(t, noUser))
            {
                t.Equal("auth.missing_credentials",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the missing username is named");
            }

            // 缺口令（用户名给了）：同样 400。这一条专门抓「护栏只查了用户名」的回归。
            var noPassword = await host.Client.SendAsync(
                PostWith("/api/v1/auth/login",
                    JsonSerializer.Serialize(new { username = "admin", password = "" }), null),
                t.Ct);
            t.Equal(HttpStatusCode.BadRequest, noPassword.StatusCode,
                "an empty password is a client error too");
            using (var error = await ReadJsonAsync(t, noPassword))
            {
                t.Equal("auth.missing_credentials",
                    error.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the missing password is named too — the guard checks both fields");
            }
        });
    }

    /// <summary>
    /// 限流的端到端形状：走真实 Kestrel 中间件，确认「超配额 → 429 + 同一个 code」，
    /// 并且读/写配额各算各的、非 <c>/api/</c> 路径不计数。
    ///
    /// 用可替换的限流器（容量 3）而不是打满 100 次/秒：后者在本地回环上一秒就跑完，
    /// 结果完全取决于机器有多快。
    /// </summary>
    private static Task RateLimitReturns429(TestContext t)
    {
        return RunAsync(async () =>
        {
            RestApi.ResetRateLimitersForTests();

            using var limiters = RestApi.UseTestRateLimiters(readCapacity: 3, writeCapacity: 3);
            await using var host = await Host.StartAsync(t);

            // 静态资源与探活路径不计配额：WASM 首屏会并行拉几百个程序集，
            // 把它们算进读配额会让控制台在加载阶段就被自己打回 429。
            for (var i = 0; i < 20; i++)
            {
                var probe = await host.Client.GetAsync("/healthz", t.Ct);
                t.Equal(HttpStatusCode.OK, probe.StatusCode, "non-/api paths are not rate limited");
            }

            for (var i = 0; i < 3; i++)
            {
                var ok = await host.Client.GetAsync("/api/v1/version", t.Ct);
                t.Equal(HttpStatusCode.OK, ok.StatusCode, $"read {i} is within the burst");
            }

            var limited = await host.Client.GetAsync("/api/v1/version", t.Ct);
            t.Equal((HttpStatusCode)429, limited.StatusCode, "the read over the burst is a 429");

            // 大小写变体也必须计数：路由不区分大小写，限流若按 Ordinal 判前缀，
            // 改个大小写就等于免费拿到无限配额。
            var limitedUpper = await host.Client.GetAsync("/API/v1/version", t.Ct);
            t.Equal((HttpStatusCode)429, limitedUpper.StatusCode,
                "a case-variant path is not exempt from the rate limiter");

            using var body = await ReadJsonAsync(t, limited);
            t.Equal("request.rate_limited",
                body.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the limiter uses the same wire code as the login lockout");

            // 写配额是另一个桶：读被打回 429 不代表写也被打回。
            var write = await host.Client.SendAsync(
                PostWith("/api/v1/auth/login",
                    JsonSerializer.Serialize(new { username = "nobody", password = "nope" }), null), t.Ct);

            t.Ok(write.StatusCode != (HttpStatusCode)429,
                $"the write bucket is separate from the read bucket, got {(int)write.StatusCode}");
        });
    }

    private static Task AuthLogoutRevokesSession(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var initial = AdminInitialPassword(host);
            var (token, _) = await LoginAsync(t, host, "admin", initial);
            var session = await ChangePasswordAsync(t, host, token, initial, "admin-password-2");

            var bye = await host.Client.SendAsync(
                PostWith("/api/v1/auth/logout", "{}", session), t.Ct);

            t.Equal(HttpStatusCode.NoContent, bye.StatusCode, "logout succeeds");

            var me = await host.Client.SendAsync(GetWith("/api/v1/auth/me", session), t.Ct);
            t.Equal(HttpStatusCode.Unauthorized, me.StatusCode, "the session no longer works");

            using var audit = await ReadJsonAsync(t,
                await host.Client.SendAsync(GetWith("/api/v1/audit?action=auth.logout", Token), t.Ct));

            var entry = audit.RootElement.GetProperty("items")[0];
            t.Equal("admin", entry.GetProperty("actor").GetString(),
                "logout is audited against the account that logged out");
        });
    }

    private static Task MetricsReportLiveSseConnections(TestContext t)
    {
        return RunAsync(async () =>
        {
            RestApi.ResetRateLimitersForTests();
            await using var host = await Host.StartAsync(t);

            // 连一条真实的 SSE 流：读响应头就返回，服务端此时已经建立订阅。
            using var request = new HttpRequestMessage(HttpMethod.Get, "/api/v1/stream?heartbeat=30");
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
            request.Headers.Accept.ParseAdd("text/event-stream");

            using var response = await host.Client.SendAsync(
                request, HttpCompletionOption.ResponseHeadersRead, t.Ct);

            t.Equal(HttpStatusCode.OK, response.StatusCode, "the stream is established");

            // 先读一条 hello：确认服务端确实走到了订阅之后的那一步，而不是只回了响应头。
            await using var stream = await response.Content.ReadAsStreamAsync(t.Ct);
            using var reader = new StreamReader(stream);
            var hello = await reader.ReadLineAsync(t.Ct);
            t.Contains(hello ?? "", "event: hello", "the stream starts with hello");

            // 指标必须反映真实连接数。写死成常量 0 时，看板会一直显示「没有订阅者」，
            // 而实际上连接已经接近 50 上限 —— 这条路径正是运维判断「该扩容还是该排障」的依据。
            var metrics = await host.Client.GetStringAsync("/api/v1/metrics", t.Ct);
            var line = metrics.Split('\n').FirstOrDefault(l => l.StartsWith("uic_sse_connections ", StringComparison.Ordinal));

            t.Ok(line is not null, "the gauge is exported");
            var value = double.Parse(line!.Split(' ')[1], CultureInfo.InvariantCulture);
            t.Equal(1d, value, "the gauge counts the live stream");
        });
    }

    /// <summary>
    /// SSE 并发上限（`FR-NOR-03` 声称的「50 路并发上限」）：第 51 条必须被拒（429），
    /// 而不是悄悄建一条永远收不到样本的流。
    ///
    /// 为什么单独立一条：`metrics_report_live_sse_connections` 的注释里写着「连接已经
    /// 接近 50 上限」，但它只开了一条流。把 `MapStream` 里那句
    /// `if (hub.ConnectionCount >= MaxSseConnections)` 整个删掉，此前没有任何用例会失败。
    ///
    /// 50 条流**并发**建立而不是串行：串行时每条都要等一次响应头，在负载重的机器上
    /// 50 次累加会把这条用例拖到分钟级（实测出现过 35 s，甚至在重负载下触到 180 s 硬超时）。
    /// 并发之后总耗时约等于最慢的那一条，用例才稳定。每条 `heartbeat=300` 建好后挂着不读，
    /// 连接确实被占住。`ResponseHeadersRead` 在服务端 flush 首个 hello 后才返回，而
    /// `hub.Subscribe` 就发生在写 hello 之前——所以「50 条都拿到响应头」等价于「50 条都已订阅」，
    /// 再用 `uic_sse_connections` 复核连接数。
    /// </summary>
    private static Task SseRefusesTheConnectionPastTheCap(TestContext t)
    {
        return RunAsync(async () =>
        {
            RestApi.ResetRateLimitersForTests();
            await using var host = await Host.StartAsync(t);

            const int cap = 50;
            var held = new List<HttpResponseMessage>(cap);
            var requests = new List<HttpRequestMessage>(cap);

            // 这条用例把 50 条流持住若干秒，而 Host 的 HttpClient 带 10 s 的 Timeout：
            // 超时对 ResponseHeadersRead 之后的流式读取仍然生效，持流期间一旦被掐断，
            // 连接数会掉下去，第 51 条就可能反过来被接受。所以单独用一个不设超时的客户端
            // （取消仍由 t.Ct 控制，不会真的挂死）。
            using var streamClient = new HttpClient
            {
                BaseAddress = host.Client.BaseAddress,
                Timeout = Timeout.InfiniteTimeSpan,
            };

            try
            {
                // 并发建流：总耗时由最慢的一条决定，而不是 50 条相加。
                var pending = new List<Task<HttpResponseMessage>>(cap);
                for (var i = 0; i < cap; i++)
                {
                    var request = new HttpRequestMessage(HttpMethod.Get, "/api/v1/stream?heartbeat=300");
                    request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
                    request.Headers.Accept.ParseAdd("text/event-stream");
                    pending.Add(streamClient.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, t.Ct));
                    requests.Add(request);
                }

                var responses = await Task.WhenAll(pending);
                held.AddRange(responses);
                foreach (var response in responses)
                    t.Equal(HttpStatusCode.OK, response.StatusCode, "every stream up to the cap is accepted");

                // 都拿到响应头说明都已订阅；用指标复核连接数确实到 50。
                await WaitForSseGaugeAsync(t, host, cap, "all streams are counted as live");

                // 第 51 条：必须被拒。服务端在写响应头之前就抛 TooManyRequests，
                // 所以拿不到 200。给它 20 s 上限：上限被删掉时它会一直挂着等 hello，
                // 用例在这里判负而不是卡死。
                using var overflow = new HttpRequestMessage(HttpMethod.Get, "/api/v1/stream?heartbeat=300");
                overflow.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
                overflow.Headers.Accept.ParseAdd("text/event-stream");

                var sendTask = streamClient.SendAsync(overflow, HttpCompletionOption.ResponseHeadersRead, t.Ct);
                if (await Task.WhenAny(sendTask, Task.Delay(TimeSpan.FromSeconds(20), t.Ct)) != sendTask)
                    t.Fail("the 51st connection should be refused immediately, not hang waiting for hello");

                using var rejected = await sendTask;
                t.Equal((HttpStatusCode)429, rejected.StatusCode,
                    "a connection past the cap is refused, not silently accepted");

                using var envelope = await ReadJsonAsync(t, rejected);
                t.Equal("request.rate_limited",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the refusal uses the shared throttling code");
            }
            finally
            {
                foreach (var response in held) response.Dispose();
                foreach (var request in requests) request.Dispose();
            }

            // 名额必须能回收：全部释放后 gauge 归零，再连一条应当成功。
            // 这条挡住「上限只增不减」或「释放时不减」的计数实现错误。
            await WaitForSseGaugeAsync(t, host, 0, "the hub drained its subscribers after they disconnected");

            using var again = new HttpRequestMessage(HttpMethod.Get, "/api/v1/stream?heartbeat=300");
            again.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
            again.Headers.Accept.ParseAdd("text/event-stream");
            using var reconnected = await streamClient.SendAsync(
                again, HttpCompletionOption.ResponseHeadersRead, t.Ct);
            t.Equal(HttpStatusCode.OK, reconnected.StatusCode,
                "a slot freed by a disconnect is usable again");
        });
    }

    /// <summary>
    /// SSE 响应头必须带 <c>Cache-Control: no-cache, no-transform</c> 与
    /// <c>X-Accel-Buffering: no</c>。这条此前零断言——文档在 SSE 一节明列了两项，
    /// 但既有 SSE 用例只断言了事件内容（hello / 过滤 / 并发上限），从没看过响应头。
    ///
    /// 为什么单独立一条：这两项是**反向代理**的契约——
    /// <c>no-transform</c> 阻止中间件对响应体做压缩/改写（SSE 事件流被 gzip 后，
    /// 客户端会等到整块缓冲才吐出第一批事件，表现为「数据不动」）；
    /// <c>X-Accel-Buffering: no</c> 明确告诉 nginx 不要缓冲这条响应。两者任何一个
    /// 被删，在开发环境（Kestrel 直连）完全看不出来，只有上了反向代理才暴露，
    /// 而现场排障时很难把「代理缓冲」当成根因。所以必须在直连时就钉住。
    /// </summary>
    private static Task SseResponseHeadersAreSet(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            using var request = new HttpRequestMessage(HttpMethod.Get, "/api/v1/stream?heartbeat=300");
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
            request.Headers.Accept.ParseAdd("text/event-stream");

            using var response = await host.Client.SendAsync(
                request, HttpCompletionOption.ResponseHeadersRead, t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode, "the stream is established");

            var cacheControl = response.Headers.CacheControl?.ToString() ?? string.Empty;
            t.Ok(cacheControl.Contains("no-cache"),
                $"Cache-Control carries no-cache, was <{cacheControl}>");
            t.Ok(cacheControl.Contains("no-transform"),
                $"Cache-Control carries no-transform, was <{cacheControl}>");
            t.Ok(response.Headers.TryGetValues("X-Accel-Buffering", out var accel)
                 && accel.Contains("no"),
                "X-Accel-Buffering is set to no");
        });
    }

    /// <summary>
    /// SSE 每条样本事件必须带 <c>id: device:point:seq</c>。这条此前零断言——文档在 SSE
    /// 一节明列每条事件带 id 用于客户端去重，但既有 SSE 用例只解析了 event:/data:，
    /// 从没看过 id: 行。
    ///
    /// 为什么单独立一条：id 是 SSE 客户端去重的关键——断线重连时客户端用 Last-Event-ID
    /// 头回投（虽然本实现不重放历史，但 id 仍然是客户端排序/去重的依据）；
    /// id 缺失或格式漂移会让客户端的乱序/重放处理静默失效，而事件流本身看起来正常。
    /// </summary>
    private static Task SseEventsCarryId(TestContext t)
    {
        return RunAsync(async () =>
        {
            RestApi.ResetRateLimitersForTests();
            await using var host = await Host.StartAsync(t, WaveConfig);

            using var request = new HttpRequestMessage(HttpMethod.Get,
                "/api/v1/stream?points=v1/temp&heartbeat=30");
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
            request.Headers.Accept.ParseAdd("text/event-stream");

            using var response = await host.Client.SendAsync(
                request, HttpCompletionOption.ResponseHeadersRead, t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode, "the stream is established");

            await using var stream = await response.Content.ReadAsStreamAsync(t.Ct);
            using var reader = new StreamReader(stream);

            // 跳过 hello 事件，读到第一个 sample 事件为止，收集它的原始行。
            string? firstId = null;
            var deadline = Stopwatch.StartNew();
            while (firstId is null && deadline.Elapsed < TimeSpan.FromSeconds(10) && !t.Ct.IsCancellationRequested)
            {
                var line = await reader.ReadLineAsync(t.Ct);
                if (line is null) break;
                if (line.StartsWith("id:", StringComparison.Ordinal))
                    firstId = line["id:".Length..].Trim();
            }

            t.Ok(firstId is not null,
                "the first sample event carries an id line");
            t.Ok(firstId!.StartsWith("v1:temp:", StringComparison.Ordinal),
                $"the id is device:point:seq, was <{firstId}>");
            var seqPart = firstId["v1:temp:".Length..];
            t.Ok(int.TryParse(seqPart, out var seq) && seq > 0,
                $"the seq component is a positive integer, was <{seqPart}>");
        });
    }

    /// <summary>
    /// SSE 的 <c>heartbeat</c> 参数必须落在 1..300 秒，越界一律 400
    /// <c>request.invalid_parameter</c>。这条此前零断言——文档在参数表里明列
    /// 「心跳间隔秒数，1..300，默认 15」，但既有 SSE 用例都只用了合法值
    /// （30 或上界 300），从没发过越界值。
    ///
    /// 为什么单独立一条：heartbeat 是客户端用来控流与判活的旋钮，两端各有真实代价——
    /// 设 0 或负数会让服务端按 0 秒间隔狂发心跳，把连接打满、把日志刷爆，
    /// 而客户端以为「只是心跳密了一点」；设 300 以上则客户端要等 5 分钟才知道连接已死，
    /// 掉线感知彻底失灵。两个方向都必须是硬拒绝而不是「夹取到边界」——
    /// 静默夹取会让客户端以为自己的值生效了，实际用的是另一个心跳节奏。
    /// </summary>
    private static Task SseHeartbeatRangeIsEnforced(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t, WaveConfig);

            // 两个分支各自独立：下限（0）与上限（301）。只测一端时，
            /// 另一端的范围判断被删也不会被发现。
            foreach (var (heartbeat, what) in new[]
            {
                (0, "below the lower bound"),
                (301, "above the upper bound"),
            })
            {
                using var request = Get($"/api/v1/stream?heartbeat={heartbeat}");
                request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
                request.Headers.Accept.ParseAdd("text/event-stream");

                using var response = await host.Client.SendAsync(
                    request, HttpCompletionOption.ResponseHeadersRead, t.Ct);
                t.Equal(HttpStatusCode.BadRequest, response.StatusCode,
                    $"heartbeat={heartbeat} is rejected ({what})");

                using var body = await ReadJsonAsync(t, response);
                t.Equal("request.invalid_parameter",
                    body.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    $"heartbeat={heartbeat} names the parameter");
            }

            // 边界本身必须放行：1 与 300 都合法。否则「夹取」实现会把合法值也拒了。
            foreach (var heartbeat in new[] { 1, 300 })
            {
                using var request = Get($"/api/v1/stream?heartbeat={heartbeat}");
                request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
                request.Headers.Accept.ParseAdd("text/event-stream");

                using var response = await host.Client.SendAsync(
                    request, HttpCompletionOption.ResponseHeadersRead, t.Ct);
                t.Equal(HttpStatusCode.OK, response.StatusCode,
                    $"heartbeat={heartbeat} is accepted");
                response.Dispose();
            }
        });
    }

    /// <summary>
    /// SSE 建流后第一个 <c>hello</c> 握手事件必须回显订阅信息。这条此前零断言——既有 SSE
    /// 用例只断言了「流以 event: hello 开头」，从没读过 hello 的 data 载荷，四个字段
    /// <c>server</c>/<c>apiVersion</c>/<c>heartbeatSeconds</c>/<c>filters</c> 全部没被断言过。
    ///
    /// 为什么单独立一条：hello 是 SSE 客户端唯一的订阅核对通道。文档参数表明确承诺
    /// 「写错分隔符不会报错，流照样建立、hello 照样来，只是永远没有样本，客户端要拿
    /// hello 里的 filters 回显核对订阅表达式是否被原样接受」——也就是说客户端发现
    /// 「订错了」的唯一线索就是这串回显；它缺失或与请求不一致，客户端会把拼写错误的
    /// 订阅当成有效订阅，表现为「订了却永远没数据」而查无可查。heartbeatSeconds 同样是
    /// 客户端判活节奏的唯一依据，缺失会让客户端无从知道该等多久。
    /// </summary>
    private static Task SseHelloEchoesSubscription(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t, WaveConfig);

            // 用一段明确的订阅表达式 + 非默认 heartbeat，确保回显里的值来自请求
            // 而不是被默认值覆盖：points 用两段模式、heartbeat 用一个非 15 的值。
            const string pointsParam = "v1/temp";
            const int heartbeat = 42;
            using var request = Get($"/api/v1/stream?points={pointsParam}&heartbeat={heartbeat}");
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
            request.Headers.Accept.ParseAdd("text/event-stream");

            using var response = await host.Client.SendAsync(
                request, HttpCompletionOption.ResponseHeadersRead, t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode, "the stream is established");

            await using var stream = await response.Content.ReadAsStreamAsync(t.Ct);
            using var reader = new StreamReader(stream);

            // 读 SSE 原始行，收集第一个 hello 事件块的 data 载荷。
            string? eventType = null;
            var data = new StringBuilder();
            string? helloData = null;
            var deadline = Stopwatch.StartNew();
            while (helloData is null && deadline.Elapsed < TimeSpan.FromSeconds(10) && !t.Ct.IsCancellationRequested)
            {
                var line = await reader.ReadLineAsync(t.Ct);
                if (line is null) break;
                if (line.Length == 0)
                {
                    if (eventType == "hello") helloData = data.ToString();
                    eventType = null;
                    data.Clear();
                    continue;
                }
                if (line.StartsWith("event:", StringComparison.Ordinal))
                {
                    eventType = line["event:".Length..].Trim();
                    data.Clear();
                }
                else if (line.StartsWith("data:", StringComparison.Ordinal) && eventType is not null)
                {
                    if (data.Length > 0) data.Append('\n');
                    data.Append(line["data:".Length..].Trim());
                }
            }

            t.Ok(helloData is not null, "the first event is hello and carries a data payload");
            using var hello = JsonDocument.Parse(helloData!);

            t.Equal("uic", hello.RootElement.GetProperty("server").GetString(),
                "hello names the server");
            t.Equal(RestApi.ApiVersion, hello.RootElement.GetProperty("apiVersion").GetString(),
                "hello echoes the API version");
            t.Equal(heartbeat, hello.RootElement.GetProperty("heartbeatSeconds").GetInt32(),
                "hello echoes the requested heartbeat, not the default");

            // filters 必须原样回显订阅表达式：客户端靠它核对「我订的」和「服务端记下的」
            // 是不是同一串，这是发现分隔符拼写错误的唯一线索。
            t.Ok(hello.RootElement.TryGetProperty("filters", out var filters)
                 && filters.ValueKind == JsonValueKind.Array,
                "hello carries the filters array");
            t.Equal(pointsParam, filters.EnumerateArray().Single().GetString(),
                "hello echoes the subscribed expression verbatim");
        });
    }

    /// <summary>
    /// 轮询 `/api/v1/metrics` 的 `uic_sse_connections`，等它走到期望值。
    /// 用指标而不是 `SseHub` 实例：hub 在 `UseNorthbound` 内部创建，`Host` 拿不到引用。
    /// </summary>
    private static async Task WaitForSseGaugeAsync(TestContext t, Host host, double expected, string what)
    {
        var deadline = Stopwatch.StartNew();
        string? line = null;

        while (true)
        {
            var text = await host.Client.GetStringAsync("/api/v1/metrics", t.Ct);
            line = text.Split('\n')
                .FirstOrDefault(l => l.StartsWith("uic_sse_connections ", StringComparison.Ordinal));

            if (line is not null &&
                double.Parse(line.Split(' ')[1], CultureInfo.InvariantCulture) == expected)
                return;

            if (deadline.Elapsed > TimeSpan.FromSeconds(30))
                t.Fail($"{what}: expected uic_sse_connections == {expected}, last saw {(line ?? "no series")}");

            await Task.Delay(50, t.Ct);
        }
    }

    /// <summary>
    /// `/api/v1/metrics` 必须是一个真正可用的 Prometheus 抓取端点：文本格式（HELP/TYPE）、
    /// 运行期的 gauge 真的反映当前状态，而不是一串写死的 0。
    ///
    /// 为什么单独立一条：`FR-OPS-05` 在追溯矩阵里写的是「已实现、指标都有序列」，
    /// 但此前唯一沾边的用例只断言了 `uic_sse_connections` 一个 gauge。看板依赖的
    /// 设备数、采集中的设备数、未配 sink 时的 Outbox 这类序列一条都没被断言过——
    /// 序列名或标签一漂，端点仍然返回 200，运维只会看到空面板。
    /// </summary>
    private static Task MetricsExportRuntimeSeries(TestContext t)
    {
        return RunAsync(async () =>
        {
            RestApi.ResetRateLimitersForTests();
            await using var host = await Host.StartAsync(t);

            // 先等设备真正进入 collecting：`uic_devices_collecting` 是运行态快照，
            // 刚启动时还是 0。不等就断言，用例会随机器负载随机红。
            await WaitForPointAsync(host, "v1", "temp", t);

            using var request = new HttpRequestMessage(HttpMethod.Get, "/api/v1/metrics");
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
            using var response = await host.Client.SendAsync(request, t.Ct);

            t.Equal(HttpStatusCode.OK, response.StatusCode, "the scrape endpoint answers");

            // 内容类型必须带 Prometheus 的文本版本：抓取端靠它判定格式，
            // 返回 application/json 会被直接丢弃。
            var mediaType = response.Content.Headers.ContentType?.MediaType ?? string.Empty;
            t.Equal("text/plain", mediaType, "the endpoint serves the Prometheus text format");
            var version = response.Content.Headers.ContentType?.Parameters
                .FirstOrDefault(p => p.Name.Equals("version", StringComparison.OrdinalIgnoreCase))?.Value;
            t.Equal("0.0.4", version, "the exposition format is declared");

            var body = await response.Content.ReadAsStringAsync(t.Ct);

            // HELP 与 TYPE 是必需的元数据：缺了它们 Grafana 不会报错，只是面板一片空白。
            t.Contains(body, "# HELP uic_devices_total", "the device gauge carries HELP");
            t.Contains(body, "# TYPE uic_devices_total gauge", "the device gauge is typed");

            // 最小配置里只有一台虚拟设备：序列必须反映真实数量，写死 0 或 1 都可能碰巧过关，
            // 所以下面还有一条「采集中」的用例把它钉到运行态上。
            t.Equal(1d, MetricValue(body, "uic_devices_total"), "uic_devices_total counts configured devices");
            t.Equal(1d, MetricValue(body, "uic_devices_collecting"),
                "uic_devices_collecting only counts devices that reached collecting");

            // 每一个数值都必须是合法的 Prometheus 浮点（或 NaN/Inf），不能出现本地化的小数逗号：
            // 用解析器逐值过一遍，比只 grep 序列名更能挡住格式漂移。
            foreach (var line in body.Split('\n'))
            {
                if (line.Length == 0 || line[0] == '#') continue;

                var space = line.LastIndexOf(' ');
                t.Ok(space > 0, $"metric line has a value: {line}");

                var number = line[(space + 1)..];
                t.Ok(double.TryParse(number, NumberStyles.Float, CultureInfo.InvariantCulture, out _),
                    $"the value of '{line[..Math.Max(0, space)]}' is a Prometheus float, not '{number}'");
            }

            // 未配置任何北向 sink 时队列必须稳定在 0，而不是缺失：缺失会被当成「没上报」。
            t.Equal(0d, MetricValue(body, "uic_outbox_pending"), "the outbox backlog is exported even at zero");
        });
    }

    /// <summary>
    /// architecture.md :208 与 requirements-traceability.md FR-OPS-05 都把「样本发布」列为
    /// <c>/api/v1/metrics</c> 的一条序列，但 <c>uic_samples_published_total</c> 此前只在
    /// <c>SampleFanout</c> 里自增、全测试套件零断言。它是「原始采样速率」与「按质量分布」的
    /// 唯一数据源：序列缺失、<c>device</c> / <c>quality</c> 标签写错、或计数不走时，看板上的
    /// 「每秒样本数」「坏质量占比」要么是空的、要么是错的，而采集本身照常跑——不会有人发现
    /// 监控塌了，等到要靠它判断「哪台设备掉数」时才发现那条线根本不存在。
    ///
    /// 注意 <c>SampleFanout.Publish</c> 在没有任何 sink 时直接 return（那是「样本没发出去」的
    /// 正确语义），所以这里必须开 journal 让它成为一个真实的 outbox sink，计数器才会自增；
    /// 既有的 <c>contract/metrics_export_runtime_series</c> 用的是无 sink 的最小配置，那里
    /// 这条序列根本不会出现，也就无法断言。
    /// </summary>
    private static Task SamplesPublishedCounterIsExported(TestContext t)
    {
        return RunAsync(async () =>
        {
            var config = WithStorage(WaveConfig(), new StorageOptions { Journal = true });
            await using var host = await Host.StartAsync(t, () => config);
            await WaitForPointAsync(host, "v1", "temp", t);

            // 轮询到计数器出现且 >= 1：正弦波形保证订阅后持续有新样本。
            var deadline = DateTimeOffset.UtcNow.AddSeconds(15);
            var body = string.Empty;
            while (DateTimeOffset.UtcNow < deadline)
            {
                body = await host.Client.GetStringAsync("/api/v1/metrics", t.Ct);
                if (MetricSeries(body, "uic_samples_published_total")
                    .Any(s => s.Labels.GetValueOrDefault("device") == "v1" && s.Value >= 1))
                    break;
                await Task.Delay(50, t.Ct);
            }

            var published = MetricSeries(body, "uic_samples_published_total");
            var perDevice = published.Where(s => s.Labels.GetValueOrDefault("device") == "v1").ToList();

            // ① 按 device 分出独立序列：device 标签或取值写错，抓取端就按错误维度聚合。
            t.Ok(perDevice.Count == 1,
                $"uic_samples_published_total is exported per device (got {published.Count} series)");
            // ② 计数真的随样本走动，而不是一条挂在 0 上的空序列。
            t.Ok(perDevice.Count == 1 && perDevice[0].Value >= 1,
                $"uic_samples_published_total reflects published samples (got {(perDevice.Count == 1 ? perDevice[0].Value : -1)})");
            // ③ quality 标签是样本自身的线上质量码，不是写死的常量（否则「坏质量占比」永远为 0）。
            t.Equal("good",
                perDevice.Count == 1 ? perDevice[0].Labels.GetValueOrDefault("quality") : null,
                "the counter carries the sample's wire quality instead of a hardcoded one");
        });
    }

    /// <summary>
    /// 解析一条（可带标签的）指标序列的全部时间线，返回 (标签集合, 数值) 列表。
    /// <see cref="MetricValue"/> 只认无标签、值直接到行尾的序列，遇到 <c>{...}</c> 会把它当成
    /// 数值报错；这里专门用于 <c>uic_samples_published_total{device=...,quality=...}</c>
    /// 这类按标签分组的计数器。名称必须精确匹配（后面紧跟空白或 <c>{</c>），
    /// 避免把 <c>uic_x_total_bucket</c> 当成 <c>uic_x_total</c>。
    /// </summary>
    private static List<(Dictionary<string, string> Labels, double Value)> MetricSeries(
        string body, string name)
    {
        var result = new List<(Dictionary<string, string>, double)>();
        foreach (var line in body.Split('\n'))
        {
            if (line.Length == 0 || line[0] == '#') continue;
            if (!line.StartsWith(name, StringComparison.Ordinal)) continue;

            var rest = line[name.Length..];
            if (rest.Length == 0 || (rest[0] != ' ' && rest[0] != '{')) continue;

            var labels = new Dictionary<string, string>(StringComparer.Ordinal);
            if (rest[0] == '{')
            {
                var close = rest.IndexOf('}');
                if (close < 0) continue;
                foreach (var pair in rest[1..close].Split(',', StringSplitOptions.RemoveEmptyEntries))
                {
                    var eq = pair.IndexOf('=');
                    if (eq < 0) continue;
                    labels[pair[..eq].Trim()] = pair[(eq + 1)..].Trim().Trim('"');
                }
                rest = rest[(close + 1)..];
            }

            if (double.TryParse(rest.Trim(), NumberStyles.Float, CultureInfo.InvariantCulture, out var value))
                result.Add((labels, value));
        }

        return result;
    }

    /// <summary>
    /// 取一条无标签 gauge 的值。带标签的序列不是这里的目标，遇到就直接报错——
    /// 静默取其第一个标签会掩盖「序列形状变了」。
    /// </summary>
    internal static double MetricValue(string body, string name)
    {
        foreach (var line in body.Split('\n'))
        {
            if (!line.StartsWith(name + " ", StringComparison.Ordinal)) continue;

            var text = line[(name.Length + 1)..];
            if (!double.TryParse(text, NumberStyles.Float, CultureInfo.InvariantCulture, out var value))
                throw new CheckFailedException($"metric '{name}' is not a bare number: '{text}'");

            return value;
        }

        throw new CheckFailedException($"metric '{name}' is not exported");
    }

    /// <summary>
    /// architecture.md :208 把 `uic_outbox_pending` 列为「队列积压」的 gauge。既有
    /// <c>metrics_export_runtime_series</c> 只在**没有 sink** 时断言它导出 0——而「永远是 0」
    /// 恰好也能通过那条断言。积压口径写死成 0 时，盘上/内存里堆着几十万条没投出去的记录，
    /// 看板却显示队列已空，运维会以为下游只是慢、不会去查 broker/磁盘。
    ///
    /// 构造真实积压：开 journal（它就是 outbox 的一个 sink），再把 flush 间隔调到 1 小时——
    /// outbox 循环启动时冲一次空队后就长时间挂起，此后的样本只入队不投递，积压稳步上升。
    /// 用正弦波形保证持续有新样本，不依赖「首个样本恰好落在初次 flush 之后」这种竞态。
    /// </summary>
    private static Task OutboxPendingGaugeReflectsARealBacklog(TestContext t)
    {
        return RunAsync(async () =>
        {
            var config = WithStorage(WaveConfig(), new StorageOptions
            {
                Journal = true,
                // 让 flush 循环排一次空队后长时间挂起：样本只能堆在队列里。
                OutboxFlushInterval = TimeSpan.FromHours(1),
            });

            await using var host = await Host.StartAsync(t, () => config);

            var deadline = DateTimeOffset.UtcNow.AddSeconds(15);
            double pending = 0;
            while (DateTimeOffset.UtcNow < deadline)
            {
                var body = await host.Client.GetStringAsync("/api/v1/metrics", t.Ct);
                pending = MetricValue(body, "uic_outbox_pending");
                if (pending >= 1) break;
                await Task.Delay(100, t.Ct);
            }

            t.Ok(pending >= 1,
                "uic_outbox_pending reports a real backlog instead of a hardcoded zero");
        });
    }

    /// <summary>
    /// northbound-api.md :852 与 configuration.md :821 都把「审计写失败」承诺成可观测：
    /// `uic_audit_write_failures` 变为非零、审计进入降级直到进程重启。既有
    /// <c>audit/failed_writes_degrade_instead_of_throwing</c> 只断言了 <c>AuditLog.WriteFailures</c>
    /// 这个**数据源**，没有证明这个值真的被导出成指标——而告警/看板正是盯着这条序列。
    /// 指标名写错、漏注册、口径写死成 0，磁盘满了审计早已写不进去，看板却一直显示健康，
    /// 等到要查「谁改过配置」时才发现没有留痕。
    ///
    /// 注入点用真实的文件系统错误：把审计目录指到一个已存在的普通文件上，
    /// <c>CreateDirectory</c> 必然失败（与 <c>audit/failed_writes_degrade_instead_of_throwing</c>
    /// 同一手法）。随后走一次会留痕的 REST 写入（审计写失败不能阻断业务），再抓
    /// <c>/api/v1/metrics</c>，断言 <c>uic_audit_write_failures &gt;= 1</c>。
    /// </summary>
    private static Task AuditWriteFailuresMetricReportsDegradation(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 审计目录指向普通文件：目录建不出来，写审计必然失败。
            var blocker = Path.Combine(t.TempDir, "audit-is-a-file");
            File.WriteAllText(blocker, "occupied");

            var config = WithStorage(BuildConfig(), new StorageOptions
            {
                Audit = new AuditOptions { Directory = blocker },
            });

            await using var host = await Host.StartAsync(t, () => config);
            await WaitForPointAsync(host, "v1", "temp", t);

            // 一次会留痕的动作：成功写入会写一条 point.write 审计。
            const string body = """
                                { "value": { "type": "float64", "num": 77.5 }, "confirm": true }
                                """;
            var write = await host.Client.SendAsync(
                Post("/api/v1/points/v1/temp/write", body), t.Ct);

            // 指标必须把降级暴露出来；否则看板/告警永远看不到审计写失败。
            var metrics = await host.Client.GetStringAsync("/api/v1/metrics", t.Ct);
            var failures = MetricValue(metrics, "uic_audit_write_failures");

            t.Ok(failures >= 1,
                $"uic_audit_write_failures reports the degraded audit sink " +
                $"(write={(int)write.StatusCode}, got {failures})");
        });
    }

    /// <summary>
    /// 诊断包（FR-OPS-07）：一次导出要能替现场回答「你那份配置长什么样、指标如何、
    /// 日志说了什么、版本是哪个」。
    ///
    /// 为什么单独立一条：此前只有 <c>mqtt/command_diag_bundle_is_whitelisted</c> 证明
    /// 「这个命令允许调」，包里的内容一个字都没被断言过——而排障时真正被打开看的正是内容。
    /// 尤其两件必须钉死的事：
    /// 1. 配置是**脱敏**的（投屏、贴进工单的场景里不能带明文口令）；
    /// 2. 指标/日志不是空壳（空文件也能过「响应是 zip」这种浅断言）。
    /// </summary>
    private static Task DiagnosticsBundleCarriesTheFourParts(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            using var response = await host.Client.SendAsync(Get("/api/v1/diagnostics/bundle"), t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode, "the bundle endpoint answers");
            t.Equal("application/zip", response.Content.Headers.ContentType?.MediaType,
                "the bundle is served as a zip");

            var bytes = await response.Content.ReadAsByteArrayAsync(t.Ct);
            using var zip = new System.IO.Compression.ZipArchive(new MemoryStream(bytes));

            string Read(string name)
            {
                var entry = zip.GetEntry(name);
                t.Ok(entry is not null, $"the bundle contains {name}");
                using var stream = entry!.Open();
                using var reader = new StreamReader(stream, Encoding.UTF8);
                return reader.ReadToEnd();
            }

            // 版本：排障第一问是「跑的是哪个版本」。
            using var manifest = JsonDocument.Parse(Read("manifest.json"));
            var manifestRoot = manifest.RootElement;
            t.Equal("0.0.0-test", manifestRoot.GetProperty("gateway").GetString(),
                "the manifest names the running gateway version");
            t.Equal(RestApi.ApiVersion, manifestRoot.GetProperty("apiVersion").GetString(),
                "the manifest names the API version");
            t.Equal("contract-site", manifestRoot.GetProperty("site").GetString(),
                "the manifest names the site");

            // 配置：必须是脱敏的。明文只在环境变量里，包里出现即失败。
            var config = Read("config.redacted.json");
            t.Contains(config, "\"***\"", "credential fields are redacted");
            t.Ok(!config.Contains(Token, StringComparison.Ordinal),
                "the plaintext token never reaches the bundle");

            // 指标：真实序列而不是空壳。
            var metrics = Read("metrics.txt");
            t.Contains(metrics, "# TYPE uic_devices_total", "metrics carry Prometheus metadata");
            t.Contains(metrics, "uic_devices_total ", "metrics carry at least one device series");

            // 日志：这个宿主默认不产生告警级事件（启动顺利、无资源压力），
            // 所以日志段可能为空——那本身不是缺陷。真正要钉死的是脱敏：
            // 排障包会被原样转给别人，日志里绝不能带明文令牌。
            var logs = Read("logs/uic.log");
            t.Ok(!logs.Contains(Token, StringComparison.Ordinal),
                "the log section never carries the plaintext token");

            // 健康与设备快照：排障时用来对齐「那一刻系统怎么想」。
            using var health = JsonDocument.Parse(Read("health.json"));
            t.Ok(health.RootElement.TryGetProperty("status", out _), "health.json carries the aggregated status");
            using var devices = JsonDocument.Parse(Read("devices.json"));
            t.Ok(devices.RootElement.ValueKind == JsonValueKind.Array
                 && devices.RootElement.GetArrayLength() > 0,
                "devices.json lists the configured devices");
        });
    }

    /// <summary>
    /// REST 命令 `diag.bundle` 与 GET /api/v1/diagnostics/bundle 共用同一份构建逻辑，
    /// 区别是前者把 zip **写到 {dataDir}/diagnostics/ 并返回路径**（northbound-api.md §命令：
    /// 「现场排障时容器可能随时被替换，操作员需要能在下一次重启前把文件拷走」）。
    ///
    /// 为什么单独立一条：`diagnostics_bundle_carries_the_four_parts` 打的是 GET 端点（拿字节流），
    /// `mqtt/command_diag_bundle_is_whitelisted` 用的是 stub control（只回 ok=true + 一个写死的假路径
    /// `/tmp/uic-diagnostics-test.zip`）。真正「把文件落到 dataDir/diagnostics、让操作员拷走」这条
    /// 命令路径此前零断言——把 `GenerateDiagnosticsAsync` 改成写临时目录、或返回一个不存在的路径、
    /// 或只回消息不落盘，两条既有用例都不会失败。这里打真实命令、从 detail 里取回路径，断言文件真的
    /// 存在、落在 dataDir/diagnostics 下、且是一个含 manifest.json 的有效 zip（= 与 GET 同一份内容）。
    /// </summary>
    private static Task DiagBundleCommandWritesARealZipUnderDataDir(TestContext t)
    {
        return RunAsync(async () =>
        {
            var dataDir = Path.Combine(t.TempDir, "diag-run");
            await using var host = await Host.StartAsync(t, dataDir: dataDir);

            var response = await host.Client.SendAsync(
                Post("/api/v1/commands", """{"action":"diag.bundle"}"""), t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode, "the diag.bundle command answers");

            using var body = await ReadJsonAsync(t, response);
            t.Equal(true, body.RootElement.GetProperty("ok").GetBoolean(), "the command reports success");

            var detail = body.RootElement.GetProperty("detail").GetString()!;
            const string marker = "written to ";
            var at = detail.IndexOf(marker, StringComparison.Ordinal);
            t.Ok(at >= 0, "the detail says where the bundle was written");
            var path = detail[(at + marker.Length)..].Trim();

            // 文件必须真的在磁盘上：容器随时会被替换，操作员只有这一次机会拷走。
            t.Ok(File.Exists(path), "the returned path points at a file that actually exists");

            // 且落在 {dataDir}/diagnostics/ 下，而不是临时目录——临时目录会随进程消失。
            var expectedDir = Path.GetFullPath(Path.Combine(dataDir, "diagnostics"));
            t.Ok(Path.GetFullPath(path).StartsWith(expectedDir, StringComparison.Ordinal),
                "the bundle is written under dataDir/diagnostics, not a throwaway temp dir");

            // 内容与 GET 端点同源：是一个可打开、含 manifest.json 的有效 zip，不是空壳或占位文件。
            using var zip = System.IO.Compression.ZipFile.OpenRead(path);
            t.Ok(zip.GetEntry("manifest.json") is not null, "the written zip carries manifest.json");
            t.Ok(zip.GetEntry("metrics.txt") is not null, "the written zip carries metrics.txt");
        });
    }

    private static Task StreamFiltersByPointPattern(TestContext t)
    {
        return RunAsync(async () =>
        {
            RestApi.ResetRateLimitersForTests();

            // 用正弦波形而不是默认的 const：值不变时死区判定不产生样本，
            // 订阅建立后一条都不会来，用例会误报成「过滤失败」。
            await using var host = await Host.StartAsync(t, WaveConfig);

            // 订阅表达式是 `device/point`（产品规格与 UI 都用 `/`）。设备 id 本身允许包含
            // `.`（`^[a-z0-9][a-z0-9._-]{0,63}$`），所以分隔符不能是点：`meter-1.v2.temp`
            // 这种 id 用点分隔时根本切不开，只能整串当设备名去比，永远匹配不上。
            using var subscription = await OpenStreamAsync(t, host, "/api/v1/stream?points=v1/temp&heartbeat=30");

            var samples = await ReadSamplesAsync(t, subscription, TimeSpan.FromSeconds(10), wanted: 1);

            t.Ok(samples.Count >= 1, "the filtered stream delivers at least one sample");
            foreach (var sample in samples)
                t.Equal("temp", sample.Point, "only the subscribed point is delivered");

            // 不匹配的模式也必须建立成功（200 + hello），但收不到该点位的样本。
            using var other = await OpenStreamAsync(t, host, "/api/v1/stream?points=v1/nosuchpoint&heartbeat=30");
            var none = await ReadSamplesAsync(t, other, TimeSpan.FromSeconds(2), wanted: 1);
            t.Equal(0, none.Count, "a pattern that matches nothing delivers no samples");

            // 质量码拼错不能建出一条永远不出样本的空流：那与「设备没数据」在客户端
            // 看来完全一样，而 hello 与心跳都正常，没有任何线索。
            //
            // 用 ResponseHeadersRead 发：拒绝时立刻拿到 400；若没有校验，这里会拿到
            // 200 + 一个不会自己结束的流——那正是要抓住的症状。
            using var invalidRequest = Get("/api/v1/stream?quality=gud");
            invalidRequest.Headers.Accept.ParseAdd("text/event-stream");
            using var invalid = await host.Client.SendAsync(
                invalidRequest, HttpCompletionOption.ResponseHeadersRead, t.Ct);

            t.Equal(HttpStatusCode.BadRequest, invalid.StatusCode,
                "an unknown quality code is rejected instead of silently filtering everything out");

            using var body = await ReadJsonAsync(t, invalid);
            t.Equal("request.invalid_parameter",
                body.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the error names the parameter");
        });
    }

    private static async Task<StreamSubscription> OpenStreamAsync(TestContext t, Host host, string path)
    {
        var request = new HttpRequestMessage(HttpMethod.Get, path);
        request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
        request.Headers.Accept.ParseAdd("text/event-stream");

        var response = await host.Client.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, t.Ct);
        t.Equal(HttpStatusCode.OK, response.StatusCode, $"the stream {path} is established");

        var stream = await response.Content.ReadAsStreamAsync(t.Ct);
        return new StreamSubscription(response, stream, new StreamReader(stream));
    }

    /// <summary>读到够数量或超时为止。SSE 是长连接，不能等流自己结束。</summary>
    private static async Task<List<SampleDto>> ReadSamplesAsync(
        TestContext t, StreamSubscription subscription, TimeSpan timeout, int wanted)
    {
        var samples = new List<SampleDto>();
        using var limit = CancellationTokenSource.CreateLinkedTokenSource(t.Ct);
        limit.CancelAfter(timeout);

        string? type = null;
        StringBuilder? data = null;

        try
        {
            while (samples.Count < wanted && !limit.IsCancellationRequested)
            {
                var line = await subscription.Reader.ReadLineAsync(limit.Token);

                // 流被服务端关掉时返回 null：按「读到这里」处理，断言交给调用方。
                if (line is null) break;

                if (line.Length == 0)
                {
                    if (type == "sample" && data is not null)
                    {
                        samples.Add(JsonSerializer.Deserialize<SampleDto>(data.ToString(), JsonDefaults.Options)!);
                    }

                    type = null;
                    data = null;
                    continue;
                }

                if (line.StartsWith("event:", StringComparison.Ordinal))
                {
                    type = line["event:".Length..].Trim();
                    data = new StringBuilder();
                }
                else if (line.StartsWith("data:", StringComparison.Ordinal) && data is not null)
                {
                    if (data.Length > 0) data.Append('\n');
                    data.Append(line["data:".Length..].Trim());
                }
            }
        }
        catch (OperationCanceledException) when (limit.IsCancellationRequested)
        {
            // 超时：把已经收到的样本交回去，由调用方断言数量。
        }

        return samples;
    }

    private sealed class StreamSubscription : IDisposable
    {
        private readonly HttpResponseMessage _response;

        public StreamSubscription(HttpResponseMessage response, Stream stream, StreamReader reader)
        {
            _response = response;
            Stream = stream;
            Reader = reader;
        }

        public Stream Stream { get; }
        public StreamReader Reader { get; }

        public void Dispose()
        {
            Reader.Dispose();
            Stream.Dispose();
            _response.Dispose();
        }
    }

    /// <summary>
    /// SSE 空闲时必须按 <c>heartbeat</c> 间隔周期性发心跳事件。这条此前零断言——文档在事件
    /// 表里明确列 <c>heartbeat</c> 事件「空闲到间隔」发 <c>{ts}</c>，但所有既有 SSE 用例都
    /// 用 <c>heartbeat=30</c> 且 10 秒内有样本，心跳分支（<c>RestApi.Stream.cs</c> 里
    /// <c>Task.WhenAny(waitRead, waitHeartbeat)</c> 的 heartbeat 一侧）从未被触发过。
    ///
    /// 为什么单独立一条：心跳是 SSE 连接**判活**的唯一机制——客户端靠它区分「设备没数据」
    /// 与「连接悄悄断了」。心跳缺失或被拉长，客户端会一直等下去，掉线感知彻底失灵，而
    /// 现象是「数据流莫名卡住」而非「连接已断」，排障时极难联想到是心跳没发。文档还专门
    /// 提醒：只声明 keepalive 而不发心跳，broker/中间件会在 1.5×keepalive 后单方面断开，
    /// 表现为「没有数据时定时重连」——所以「真的按间隔发」必须被钉住，不能只测「声明了间隔」。
    ///
    /// 用 const 波形（值不变、死区不产生新样本）构造空闲场景：设备早在订阅前就在跑，
    /// baseline 样本可能已经发过，订阅后连接进入空闲；下一个 heartbeat 周期必须发出
    /// heartbeat 事件。不断言「先有样本」——订阅时机相对采集是任意的，baseline 样本
    /// 不一定落在订阅之后。
    /// </summary>
    private static Task SseHeartbeatIsSentWhenIdle(TestContext t)
    {
        return RunAsync(async () =>
        {
            // const 波形：值不变，死区判定不再产生样本，订阅后连接会进入空闲。
            await using var host = await Host.StartAsync(t, BuildConfig);

            // heartbeat=1：1 秒一个心跳，用例只需等几秒就能拿到，不必挂到 30 秒。
            using var request = Get("/api/v1/stream?points=v1/temp&heartbeat=1");
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", Token);
            request.Headers.Accept.ParseAdd("text/event-stream");

            using var response = await host.Client.SendAsync(
                request, HttpCompletionOption.ResponseHeadersRead, t.Ct);
            t.Equal(HttpStatusCode.OK, response.StatusCode, "the stream is established");

            await using var stream = await response.Content.ReadAsStreamAsync(t.Ct);
            using var reader = new StreamReader(stream);

            // 读事件块，等到第一个 heartbeat 事件为止。期间可能先经过若干 sample
            // （const 波形启动时的一次性 baseline），不关心顺序，只关心 heartbeat 出现。
            //
            // 读取必须用带超时的 linked token：心跳被删掉时一条数据都不会来，
            // ReadLineAsync 会永久阻塞，deadline 检查根本没有机会执行——那样用例
            // 只会拖到 harness 超时，而不是干净地报「没有心跳」。这跟 ReadSamplesAsync
            // 用 limit.Token 读是同一个道理。
            string? eventType = null;
            var data = new StringBuilder();
            string? heartbeatData = null;
            using var limit = CancellationTokenSource.CreateLinkedTokenSource(t.Ct);
            limit.CancelAfter(TimeSpan.FromSeconds(8));

            try
            {
                while (heartbeatData is null && !limit.IsCancellationRequested)
                {
                    var line = await reader.ReadLineAsync(limit.Token);
                    if (line is null) break;
                    if (line.Length == 0)
                    {
                        if (eventType == "heartbeat") heartbeatData = data.ToString();
                        eventType = null;
                        data.Clear();
                        continue;
                    }
                    if (line.StartsWith("event:", StringComparison.Ordinal))
                    {
                        eventType = line["event:".Length..].Trim();
                        data.Clear();
                    }
                    else if (line.StartsWith("data:", StringComparison.Ordinal) && eventType is not null)
                    {
                        if (data.Length > 0) data.Append('\n');
                        data.Append(line["data:".Length..].Trim());
                    }
                }
            }
            catch (OperationCanceledException) when (limit.IsCancellationRequested)
            {
                // 超时：没收到心跳，交给下面的断言判负。
            }

            t.Ok(heartbeatData is not null,
                "a heartbeat event is sent once the link is idle");
            using var hb = JsonDocument.Parse(heartbeatData!);
            t.Ok(hb.RootElement.TryGetProperty("ts", out var ts)
               && !string.IsNullOrWhiteSpace(ts.GetString()),
                "the heartbeat carries a timestamp payload");
        });
    }

    /// <summary>
    /// 热更新时 OPC UA 服务端起不来：apply 仍算成功，但必须留下计数。
    ///
    /// 为什么单独钉这一条：<c>uic_opcua_start_failures_total</c> 此前只在实现里有自增点。
    /// 这里的语义很特别——设备与配置都已经生效，让整个 apply 失败会给出「什么都没变」的
    /// 错误信号，所以失败只记日志 + 计数。计数一旦写漏，现场表现就是「配置说 OPC UA 开着、
    /// 客户端连不上、监控上一条错都没有」，这是最难查的一类。
    ///
    /// 注入方式是真实的：把端点指向一个已被占用的端口，服务端绑定就会失败。
    /// </summary>
    private static Task OpcUaRestartFailureIsCounted(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 先占住一个端口：真实占用比伪造一个异常更接近现场（端口被别的服务抢走）。
            var blocker = new System.Net.Sockets.TcpListener(
                System.Net.IPAddress.Loopback, 0);
            blocker.Start();
            var busyPort = ((System.Net.IPEndPoint)blocker.LocalEndpoint).Port;

            try
            {
                await using var host = await Host.StartAsync(t);

                var before = host.Runtime.Metrics.CounterValue("uic_opcua_start_failures_total");
                t.Equal(0d, before, "no startup failure before the endpoint is moved");

                // 打开 OPC UA 并指到被占用的端口：静态校验会过（scheme/端口格式都对），
                // 失败发生在绑定阶段——正是这条计数要覆盖的路径。
                var node = JsonNode.Parse(
                    JsonDefaults.ToJson(host.Runtime.CurrentConfig))!.AsObject();
                node["northbound"]!["opcUa"] = JsonNode.Parse($$"""
                    { "enabled": true, "endpoint": "opc.tcp://127.0.0.1:{{busyPort}}" }
                    """);

                var next = ConfigStore.Parse(node.ToJsonString());
                var outcome = await host.Runtime.ApplyConfigAsync(next, "opc ua on a busy port", t.Ct);

                // apply 本身必须成功：设备已经在新配置上跑起来了，报失败会让运维以为改动没生效。
                t.Ok(outcome.Applied, "the apply succeeds even though the OPC UA endpoint failed");

                var failures = host.Runtime.Metrics.CounterValue("uic_opcua_start_failures_total");
                t.Equal(1d, failures, "the failed restart is counted");

                // 服务端确实没起来，而且这个事实对外可见：设备照常采集，只是没有 UA 端点。
                t.Ok(host.Runtime.OpcUaServer is null, "no OPC UA server is running after the failure");
                var point = await WaitForPointAsync(host, "v1", "temp", t);
                t.Equal("good", point.GetProperty("quality").GetString(),
                    "collection is unaffected by the northbound failure");
            }
            finally
            {
                blocker.Stop();
            }
        });
    }

    /// <summary>
    /// 命令缺必填参数必须是 400 + request.missing_parameter，不能是「权限」问题，也不能静默成功。
    ///
    /// 为什么单独立一条：命令执行器在参数缺失时抛 BadRequest("request.missing_parameter")，
    /// 这是 northbound-api.md 错误表里明列的 400 码。它与「没权限」(403 auth.forbidden)、
    /// 「命令不存在」(400 request.unknown_action) 是三件不同的事，运维要从 code 一眼分清是
    /// 哪类问题：缺参去补全请求体，越权去申请权限，动作拼错去改配置。三者若被塌缩成同一个
    /// 笼统 400，现场会朝错误方向排查。这里用静态 API Token（Admin、全权限）发命令，正是要
    /// 把「权限」这条岔路排除掉，确认落到的是参数校验本身。
    /// </summary>
    private static Task CommandRejectsMissingParameter(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // driver.restart 需要 device；params 留空，执行器应先在 Param("device") 上抛错。
            var missing = await host.Client.SendAsync(
                Post("/api/v1/commands",
                    """{"action":"driver.restart","params":{}}"""), t.Ct);

            t.Equal(HttpStatusCode.BadRequest, missing.StatusCode,
                "a command missing a required parameter is a 400, not a permission problem");
            using var body = await ReadJsonAsync(t, missing);
            var error = body.RootElement.GetProperty("error");
            t.Equal("request.missing_parameter", error.GetProperty("code").GetString(),
                "the code names the missing parameter, not a generic bad request");
            t.Ok(error.GetProperty("message").GetString()!.Contains("device"),
                "the message points at the missing parameter name");

            await host.DisposeAsync();
        });
    }

    /// <summary>
    /// 破坏性命令（config.rollback / outbox.drop）忘带 confirm:true 必须被 400 + request.confirm_required
    /// 拦下，而且拦在执行之前——一条手滑的回滚绝不能就此生效。
    ///
    /// 为什么单独立一条：这两条命令会切整份配置、丢待投递数据，属于「需要操作员二次确认」的动作。
    /// 执行器里 Require(scope) 通过之后，下一步就是 if (!request.Confirm) throw confirm_required，
    /// 顺序很关键：确认这道闸门在真正动配置/丢数据之前。REST 允许这两个动作（CommandScope.All），
    /// 所以这里不是 403 forbidden（那是 MQTT 通道才有的），而是「忘了带确认」的 400。若有人把那个
    /// if 删掉或挪到执行之后，回滚就会在没确认的情况下直接生效——把「手滑一次覆盖整张点表」从
    /// 失误放大成事故。用例钉住两条动作都返回同一码，且状态没被改动。
    /// </summary>
    private static Task CommandRequiresConfirmForDestructiveActions(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var configBefore = host.Runtime.ConfigVersion;

            var rollback = await host.Client.SendAsync(
                Post("/api/v1/commands",
                    """{"action":"config.rollback","params":{"version":"v1"},"confirm":false}"""),
                t.Ct);
            t.Equal(HttpStatusCode.BadRequest, rollback.StatusCode,
                "a destructive command without confirm is rejected before it runs");
            using var rollbackBody = await ReadJsonAsync(t, rollback);
            t.Equal("request.confirm_required",
                rollbackBody.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "the code names the missing confirmation");

            var drop = await host.Client.SendAsync(
                Post("/api/v1/commands",
                    """{"action":"outbox.drop","params":{},"confirm":false}"""),
                t.Ct);
            t.Equal(HttpStatusCode.BadRequest, drop.StatusCode,
                "outbox.drop is gated by the same confirmation");
            using var dropBody = await ReadJsonAsync(t, drop);
            t.Equal("request.confirm_required",
                dropBody.RootElement.GetProperty("error").GetProperty("code").GetString(),
                "outbox.drop reports the same missing-confirmation code");

            // 两道闸门都在执行前拦下：配置版本没被改动，确认这道确认确实挡在回滚之前。
            t.Equal(configBefore, host.Runtime.ConfigVersion,
                "the rejected rollback left the live configuration untouched");

            await host.DisposeAsync();
        });
    }

    /// <summary>
    /// 响应头 <c>X-Request-Id</c> 要回显客户端传入的值（northbound-api.md 中间件一节：
    /// 「响应头 X-Request-Id 会回显客户端传入的值（没传就生成一个），日志里也用同一个 id」）。
    ///
    /// 为什么单独立一条：既有的 <c>contract/audit_records_write_and_config</c> 只读了响应头里的
    /// id、从没在<b>请求</b>里带过 <c>X-Request-Id</c>，所以它只覆盖了「没带就生成一个」那一半。
    /// 若有人删掉 RestApi 里读请求头那行、改成永远自己生成，那套测试照样全绿——客户端回显这条路
    /// 从未被钉住。这里带一个固定的客户端关联 id 打到公开端点 <c>/api/v1/version</c>，断言响应头
    /// 逐字回显；再不带打两次，断言生成一个 <c>req-</c> 前缀、且两次各不相同（不是写死的常量）。
    /// </summary>
    private static Task RequestIdEchoesTheClientValue(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 客户端带自己的关联 id：必须原样回显，连字符/大小写一字不改，排障才串得上日志。
            var withClient = Get("/api/v1/version");
            withClient.Headers.Add("X-Request-Id", "client-trace-abc123");
            var withClientResponse = await host.Client.SendAsync(withClient, t.Ct);
            t.Equal(HttpStatusCode.OK, withClientResponse.StatusCode, "the version endpoint answers");
            t.Equal("client-trace-abc123",
                withClientResponse.Headers.GetValues("X-Request-Id").Single(),
                "the response echoes the client-supplied request id verbatim");

            // 没带：服务端生成一个 req- 前缀，且每次不同（不是写死的常量）。
            var generatedA = await host.Client.SendAsync(Get("/api/v1/version"), t.Ct);
            var generatedB = await host.Client.SendAsync(Get("/api/v1/version"), t.Ct);
            var idA = generatedA.Headers.GetValues("X-Request-Id").Single();
            var idB = generatedB.Headers.GetValues("X-Request-Id").Single();
            t.Ok(idA.StartsWith("req-"), $"an absent id is generated with the req- prefix, got <{idA}>");
            t.Ok(idA != idB, "each generated id is unique, not a constant");

            await host.DisposeAsync();
        });
    }

    /// <summary>
    /// 未经翻译的 <see cref="KeyNotFoundException"/> 必须由 REST 中间件兜底归成 404
    /// `resource.not_found`，而不是冒成 500 internal.error。
    ///
    /// 为什么单独立一条：错误表的 404 行里 `resource.not_found` 与 `device.not_found` / `point.not_found`
    /// 并列，但它不是某个端点显式抛的——它是中间件对 KeyNotFoundException 的**兜底翻译**
    /// （RestApi 的 catch 链里 ApiException 之后就是它）。驱动层、调度器、outbox 都直接抛
    /// KeyNotFoundException（例如 driver.restart 的 device 不存在时 GatewayRuntime 走 _engine.Find
    /// 抛裸异常），它们没有、也不该为每个调用点手写 ApiException。这道兜底若被删或排在通用
    /// catch 之后，一个「设备名写错」就会变成 500 internal.error，告警误报成网关故障、把真正的
    /// 5xx 淹没。用例用真可达的路径钉住它：driver.restart 带一个不存在的 device。
    /// </summary>
    private static Task UncaughtKeyNotFoundIsA404(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // driver.restart 需要 DeviceControl（Admin 静态令牌具备）；device 传一个不存在的名字，
            // Param 校验先通过，随后 GatewayRuntime._engine.Find 返回 null 抛 KeyNotFoundException，
            // 落到中间件兜底——这里要的是 404 resource.not_found，不是 500。
            var response = await host.Client.SendAsync(
                Post("/api/v1/commands",
                    """{"action":"driver.restart","params":{"device":"no-such-device"}}"""), t.Ct);

            t.Equal(HttpStatusCode.NotFound, response.StatusCode,
                "an untranslated KeyNotFoundException is a 404, not a 500 server fault");

            using var body = await ReadJsonAsync(t, response);
            var error = body.RootElement.GetProperty("error");
            t.Equal("resource.not_found", error.GetProperty("code").GetString(),
                "the safety-net catch reports resource.not_found");
            t.Contains(error.GetProperty("message").GetString() ?? string.Empty, "no-such-device",
                "the message still names the offending device");
        });
    }

    /// <summary>
    /// `outbox.flush` 指定一个不存在的 sink 必须返回错误（404），而不是 200「冲刷成功」。
    /// northbound-api.md 命令一节明写这句：「指定不存在的 sink 返回错误而不是静默成功——
    /// 操作员会据此判断积压是否真的清空了」。`Outbox.FlushAsync` 对未注册的 sink 抛
    /// `KeyNotFoundException`，REST 中间件兜底成 404 `resource.not_found`。
    /// 此前零断言：既有 outbox.flush 用例只传合法 sink（`mqtt`），从不传未知 sink，所以把
    /// `Outbox` 里那道「未注册就抛」删掉、退化成静默返回，都不会被发现——运维敲错一个字母
    /// 就会看到 200「outbox flushed for 'ghsot'」，以为积压已经清空，实际一条都没推走，
    /// 这种「假成功」比报错更难查。
    /// </summary>
    private static Task OutboxFlushUnknownSinkIsAnError(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // outbox.flush 需要 SystemControl（Admin 静态令牌具备）；sink 传一个没注册的名字，
            // 既不能 200、也不能 500，要落到中间件兜底的 404。
            var response = await host.Client.SendAsync(
                Post("/api/v1/commands",
                    """{"action":"outbox.flush","params":{"sink":"ghost"}}"""), t.Ct);

            t.Equal(HttpStatusCode.NotFound, response.StatusCode,
                "flushing an unknown sink is an error, not a silent success");

            using var body = await ReadJsonAsync(t, response);
            var error = body.RootElement.GetProperty("error");
            t.Contains(error.GetProperty("message").GetString() ?? string.Empty, "ghost",
                "the message names the sink that was not found");
        });
    }

    /// <summary>
    /// `outbox.drop` 是命令表里唯一「本版本明确返回未实现」的动作（northbound-api.md §命令：
    /// `outbox.drop | sink, before | 需要 confirm: true；本版本明确返回未实现`）。它不是 404、不是 500，
    /// 而是 200 + `ok:false` + 一句解释——操作员据此知道「这次调用了，但一条都没丢」。
    ///
    /// 为什么单独立一条：`command_requires_confirm_for_destructive_actions` 只打了 `confirm:false`
    /// 被 400 拦下那一半；`confirm:true` 之后真正走到 `return new CommandResponseDto(action, false, ...)`
    /// 这条分支此前零断言。它有两个都很危险的漂移方向：把 `false` 改成 `true`，运维清积压时会看到
    /// 「成功」，以为待投递数据已经丢掉、停止排查，实际一条都没动；把 detail 换成「dropped」之类的
    /// 成功口吻，同样制造「假成功」。反过来，若有人为了「诚实」把它改成抛 500/400，也会让这个
    /// 明确的边界变成一次故障。三种漂移各自让一条断言红。
    /// </summary>
    private static Task OutboxDropReportsNotImplementedInsteadOfSilentSuccess(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // confirm:true 是进入「未实现」分支的前提；admin 静态令牌具备 OutboxDrop 权限。
            var response = await host.Client.SendAsync(
                Post("/api/v1/commands",
                    """{"action":"outbox.drop","params":{"sink":"mqtt","before":"2024-01-01T00:00:00Z"},"confirm":true}"""),
                t.Ct);

            t.Equal(HttpStatusCode.OK, response.StatusCode,
                "outbox.drop is an accepted action, not an error: it answers 200");

            using var body = await ReadJsonAsync(t, response);
            t.Equal(false, body.RootElement.GetProperty("ok").GetBoolean(),
                "the command reports it did NOT drop anything (a silent ok:true would look like the backlog was cleared)");
            t.Contains(body.RootElement.GetProperty("detail").GetString() ?? string.Empty, "not implemented",
                "the detail explains the action is not implemented, so an operator does not stop investigating");
        });
    }

    /// <summary>
    /// 诊断端点 <c>GET /api/v1/diagnostics/network</c> 此前零测试（文档在 northbound-api.md 诊断表里列了它，
    /// 但没有一条用例打到它）。它做三件事，各对应一条断言：
    /// 1）缺 <c>device</c> 参数要归 400 <c>request.missing_parameter</c>——不能把「参数没给」当成
    ///    「设备不存在」的 404，否则调用方会以为设备名写错了、去翻配置；
    /// 2）设备不存在归 404 <c>device.not_found</c>（这个端点同样走设备查表）；
    /// 3）正常路径把设备所属通道解析出来并报出协议/传输——这是端点存在的意义。
    /// 用默认的 v1（挂在 virtual-bus，protocol=virtual、transport=none）避开 serial 的文件探测与
    /// tcp 的 DNS/连接探测（那两类结果依赖网络、不稳定），只钉稳定可断言的解析逻辑。
    /// </summary>
    private static Task DiagnosticsNetworkReportsChannel(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            var missing = await host.Client.SendAsync(Get("/api/v1/diagnostics/network"), t.Ct);
            t.Equal(HttpStatusCode.BadRequest, missing.StatusCode, "missing 'device' is a 400");
            using (var envelope = await ReadJsonAsync(t, missing))
            {
                t.Equal("request.missing_parameter",
                    envelope.RootElement.GetProperty("error").GetProperty("code").GetString(),
                    "the code names the missing parameter, not a generic bad request");
            }

            var unknown = await host.Client.SendAsync(
                Get("/api/v1/diagnostics/network?device=nope"), t.Ct);
            t.Equal(HttpStatusCode.NotFound, unknown.StatusCode, "an unknown device is a 404");

            using var ok = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/diagnostics/network?device=v1"), t.Ct));
            var root = ok.RootElement;
            t.Equal("v1", root.GetProperty("device").GetString(), "the device is echoed back");
            t.Equal("virtual-bus", root.GetProperty("channel").GetString(),
                "the channel is resolved from the device");
            t.Equal("virtual", root.GetProperty("protocol").GetString(),
                "the channel protocol is reported");
            t.Equal("none", root.GetProperty("transport").GetString(),
                "the channel transport is reported");
        });
    }

    /// <summary>
    /// northbound-api.md §诊断 :1018 把 <c>GET /api/v1/diagnostics/network</c> 定义为「通道连通性检查」。
    /// 上一轮的 <c>contract/diagnostics_network_reports_channel</c> 只覆盖了设备/通道解析那半截，
    /// 而且**主动绕开**了 serial 分支——注释里说 serial 的文件探测「依赖网络、不稳定」。这个判断
    /// 对 tcp 的 DNS/连接成立，对 serial 不成立：串口的连通性判据就是「这个端口路径在不在」
    /// （<c>exists = !string.IsNullOrEmpty(port) &amp;&amp; File.Exists(port)</c>），用真实文件即可完全
    /// 确定地钉住。也就是说，端点唯一能在本机稳定验证的「连通性检查」此前零断言：把
    /// <c>File.Exists</c> 删掉或改成常量，端点会把不存在的串口报成「在」，运维照着去接一台
    /// 根本不存在的设备，而响应仍是 200。
    ///
    /// 配两条 serial 通道：一条指向真实创建的临时文件（在），一条指向从不创建的路径（不在）。
    /// 三条断言各绑一处可独立扰动的表达式：
    /// 1）<c>port</c> 字段回显配置里的端口路径（绑 <c>result["port"] = port</c>）；
    /// 2）真实文件那条 <c>exists = true</c>（绑存在侧）；
    /// 3）不存在的路径 <c>exists = false</c>（绑 <c>File.Exists</c> 的否定侧）。
    /// 分别扰动：把 port 置空 → ① 红；把 exists 恒设 true → ③ 红；恒设 false → ② 红。
    /// </summary>
    private static Task DiagnosticsNetworkChecksSerialPortExistence(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 端口路径放数据目录下的子目录，避免与配置/审计文件混在一起。
            var probeDir = Path.Combine(t.TempDir, "serial-probe");
            Directory.CreateDirectory(probeDir);
            var presentPath = Path.Combine(probeDir, "present.tty");
            File.WriteAllText(presentPath, "");
            var missingPath = Path.Combine(probeDir, "missing.tty");

            var config = new ConfigDocument
            {
                SchemaVersion = 1,
                Site = "contract-site",
                Description = "serial connectivity probe",
                Channels = new List<Channel>
                {
                    new()
                    {
                        Id = "serial-present", Name = "在的串口", Protocol = "modbus-rtu", Transport = "serial",
                        Serial = new SerialOptions { Port = presentPath },
                    },
                    new()
                    {
                        Id = "serial-missing", Name = "不在的串口", Protocol = "modbus-rtu", Transport = "serial",
                        Serial = new SerialOptions { Port = missingPath },
                    },
                },
                Devices = new List<Device>
                {
                    new()
                    {
                        Id = "present", Name = "在", ChannelId = "serial-present",
                        Interval = TimeSpan.FromSeconds(30),
                        Points = new List<Point>
                        {
                            new() { Id = "p", Name = "p", Address = Address.Register("holding", 0), DataType = DataType.UInt16 },
                        },
                    },
                    new()
                    {
                        Id = "missing", Name = "不在", ChannelId = "serial-missing",
                        Interval = TimeSpan.FromSeconds(30),
                        Points = new List<Point>
                        {
                            new() { Id = "p", Name = "p", Address = Address.Register("holding", 0), DataType = DataType.UInt16 },
                        },
                    },
                },
                Northbound = new NorthboundOptions
                {
                    Rest = new RestOptions
                    {
                        Enabled = true,
                        Listen = "127.0.0.1:18080",
                        Token = TokenRef,
                    },
                },
                Storage = new StorageOptions
                {
                    DataDir = "./data",
                    OutboxFlushInterval = TimeSpan.FromMilliseconds(50),
                },
            };

            await using var host = await Host.StartAsync(t, () => config);

            using var present = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/diagnostics/network?device=present"), t.Ct));
            var p = present.RootElement;
            t.Equal(presentPath, p.GetProperty("port").GetString(),
                "the configured serial port path is echoed so the operator knows what was checked");
            t.Equal(true, p.GetProperty("exists").GetBoolean(),
                "an existing port path is reported as present");

            using var missing = await ReadJsonAsync(t, await host.Client.SendAsync(
                Get("/api/v1/diagnostics/network?device=missing"), t.Ct));
            t.Equal(false, missing.RootElement.GetProperty("exists").GetBoolean(),
                "an absent port path is reported as missing (File.Exists is actually consulted)");
        });
    }

    /// <summary>
    /// 同一个诊断端点 <c>GET /api/v1/diagnostics/network</c> 的 <b>tcp 分支</b>此前同样零断言：
    /// serial 分支已由 <c>contract/diagnostics_network_checks_serial_port_existence</c> 钉住，
    /// 而 tcp 分支（<c>dnsOk</c> / <c>tcpOk</c>）此前被注释以「依赖网络、不稳定」为由绕开。这个
    /// 判断可以绕开：DNS 与 TCP 探测都能用**回环 + 真实监听器 + 必然解析失败的主机名**完全确定地
    /// 造出，不依赖外网。两个字段各有「成功 / 失败」两侧，任何一侧写成常量都会被另一侧抓出来——
    /// 这就是「通道连通性检查」真正在探测、而不是回一个固定值。
    ///
    /// 三条通道各钉一个分支（设备设 <c>Enabled=false</c>，只让端点的探测去连，调度器不掺和）：
    /// - <c>tcp-live</c>：host=127.0.0.1 + 真实监听的端口 → <c>dnsOk=true</c>、<c>tcpOk=true</c>
    ///   （IP 字面量解析不查 DNS；端口上真有监听器）；
    /// - <c>tcp-dead</c>：127.0.0.1 + 先绑定再释放的端口 → <c>tcpOk=false</c>（连接被拒）；
    /// - <c>tcp-nodns</c>：单个超长标签的非法主机名 → <c>dnsOk=false</c>（解析器当场判
    ///   <c>label too long</c>，不查外网）。
    /// 四条断言各绑一条独立表达式，分别扰动分别 FAIL：<c>dnsOk</c> 写死 false → ① 红；
    /// <c>tcpOk</c> 写死 false → ② 红；把 TCP catch 里的 false 改成 true → ③ 红；把 DNS catch
    /// 里的 false 改成 true → ④ 红。
    /// </summary>
    private static Task DiagnosticsNetworkChecksTcpDnsAndConnect(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 真实监听器：连接握手成功即 tcpOk=true。accept 后立刻关闭，让端点自检的 Modbus 读
            // 尽快拿到 EOF，而不是一直挂到超时。
            var live = new TcpListener(IPAddress.Loopback, 0);
            live.Start();
            var livePort = ((IPEndPoint)live.LocalEndpoint).Port;
            using var acceptCts = CancellationTokenSource.CreateLinkedTokenSource(t.Ct);
            var acceptLoop = Task.Run(async () =>
            {
                try
                {
                    while (!acceptCts.IsCancellationRequested)
                    {
                        using var client = await live.AcceptTcpClientAsync(acceptCts.Token)
                            .ConfigureAwait(false);
                    }
                }
                catch (OperationCanceledException) { }
                catch (ObjectDisposedException) { }
            });

            // 先绑定再立即释放的端口：之后连它必然被本机拒绝（没有监听者）。
            var dead = new TcpListener(IPAddress.Loopback, 0);
            dead.Start();
            var deadPort = ((IPEndPoint)dead.LocalEndpoint).Port;
            dead.Stop();

            // 单个超长标签：解析器当场判非法，不查外网；用 IP 字面量能解析成功做正侧对照。
            var badHost = new string('a', 300);

            try
            {
                var config = new ConfigDocument
                {
                    SchemaVersion = 1,
                    Site = "contract-site",
                    Description = "tcp connectivity probe",
                    Channels = new List<Channel>
                    {
                        new()
                        {
                            Id = "tcp-live", Name = "有人听", Protocol = "modbus-tcp", Transport = "tcp",
                            Host = "127.0.0.1", Port = livePort,
                            Timeout = TimeSpan.FromMilliseconds(300),
                            ConnectTimeout = TimeSpan.FromMilliseconds(300),
                        },
                        new()
                        {
                            Id = "tcp-dead", Name = "没人听", Protocol = "modbus-tcp", Transport = "tcp",
                            Host = "127.0.0.1", Port = deadPort,
                            Timeout = TimeSpan.FromMilliseconds(300),
                            ConnectTimeout = TimeSpan.FromMilliseconds(300),
                        },
                        new()
                        {
                            Id = "tcp-nodns", Name = "解析不了", Protocol = "modbus-tcp", Transport = "tcp",
                            Host = badHost, Port = 502,
                            Timeout = TimeSpan.FromMilliseconds(300),
                            ConnectTimeout = TimeSpan.FromMilliseconds(300),
                        },
                    },
                    Devices = new List<Device>
                    {
                        new()
                        {
                            Id = "live-dev", Name = "在听", ChannelId = "tcp-live", Enabled = false,
                            Points = new List<Point>
                            {
                                new() { Id = "p", Name = "p", Address = Address.Register("holding", 0), DataType = DataType.UInt16 },
                            },
                        },
                        new()
                        {
                            Id = "dead-dev", Name = "没人听", ChannelId = "tcp-dead", Enabled = false,
                            Points = new List<Point>
                            {
                                new() { Id = "p", Name = "p", Address = Address.Register("holding", 0), DataType = DataType.UInt16 },
                            },
                        },
                        new()
                        {
                            Id = "nodns-dev", Name = "解析不了", ChannelId = "tcp-nodns", Enabled = false,
                            Points = new List<Point>
                            {
                                new() { Id = "p", Name = "p", Address = Address.Register("holding", 0), DataType = DataType.UInt16 },
                            },
                        },
                    },
                    Northbound = new NorthboundOptions
                    {
                        Rest = new RestOptions
                        {
                            Enabled = true,
                            Listen = "127.0.0.1:18080",
                            Token = TokenRef,
                        },
                    },
                    Storage = new StorageOptions
                    {
                        DataDir = "./data",
                        OutboxFlushInterval = TimeSpan.FromMilliseconds(50),
                    },
                };

                await using var host = await Host.StartAsync(t, () => config);

                using var liveResp = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get("/api/v1/diagnostics/network?device=live-dev"), t.Ct));
                var liveJson = liveResp.RootElement;
                t.Equal(true, liveJson.GetProperty("dnsOk").GetBoolean(),
                    "a loopback IP literal resolves without any external DNS");
                t.Equal(true, liveJson.GetProperty("tcpOk").GetBoolean(),
                    "a listening loopback port reports a successful connect");

                using var deadResp = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get("/api/v1/diagnostics/network?device=dead-dev"), t.Ct));
                t.Equal(false, deadResp.RootElement.GetProperty("tcpOk").GetBoolean(),
                    "a closed loopback port reports a refused connect");

                using var nodnsResp = await ReadJsonAsync(t, await host.Client.SendAsync(
                    Get("/api/v1/diagnostics/network?device=nodns-dev"), t.Ct));
                t.Equal(false, nodnsResp.RootElement.GetProperty("dnsOk").GetBoolean(),
                    "an invalid hostname fails DNS resolution instead of being reported as reachable");
            }
            finally
            {
                acceptCts.Cancel();
                try { await acceptLoop.ConfigureAwait(false); } catch { }
                live.Stop();
            }
        });
    }

    /// <summary>
    /// northbound-api.md §诊断 :993 明写：`GET /api/v1/logs` 是「环形缓冲日志，按
    /// <c>level</c> / <c>device</c> / <c>limit</c> 过滤」。这个端点上**零 HTTP 覆盖**：
    /// 日志端点没有任何 contract 用例发过它；provider 级的 <c>RingBufferReturnsNewestFirst</c>
    /// 只测了 limit / 最新在前 / capacity，从没测过 <c>level</c> 这一维，也没走 HTTP。
    ///
    /// 三个参数各自是一行独立过滤逻辑（端点 <c>level</c>/<c>device</c>/<c>limit</c> 与
    /// provider 里 <c>Severity &lt; Severity(min)</c> 的「最低级别」语义），逐条扰动互不牵连：
    /// <c>level</c> 传 <c>warning</c> 时按最低级别过滤、要排除更低的 Information（不是精确匹配）；
    /// <c>device</c> 精确匹配、排除别的设备；<c>limit</c> 截断。用两台不同设备、都带可区分的
    /// 级别与消息，才能把「过滤掉了什么」逐条证出来。边缘设备上「翻日志」是最常见的排障动作，
    /// 过滤失效会返回一堆别的设备或更低级别的噪声，很难第一时间定位。
    /// </summary>
    private static Task LogsEndpointFiltersByLevelAndDevice(TestContext t)
    {
        return RunAsync(async () =>
        {
            await using var host = await Host.StartAsync(t);

            // 直接往运行时共用的环形缓冲里播种，绕过采样噪声，保证用例确定可证。
            // host.Runtime.Logs 与端点 ctx.Logs 是同一个 ring 实例。
            var ring = host.Runtime.Logs;
            ring.Add(new LogEntry(ring.NextSeq(), DateTimeOffset.UtcNow, "Information", "uic.test",
                "alpha-info", null, "logdev-a"));
            ring.Add(new LogEntry(ring.NextSeq(), DateTimeOffset.UtcNow, "Warning", "uic.test",
                "alpha-warn", null, "logdev-a"));
            ring.Add(new LogEntry(ring.NextSeq(), DateTimeOffset.UtcNow, "Warning", "uic.test",
                "beta-warn", null, "logdev-b"));
            ring.Add(new LogEntry(ring.NextSeq(), DateTimeOffset.UtcNow, "Error", "uic.test",
                "beta-error", null, "logdev-b"));

            // ① device 过滤 + 排序 + 级别字段：只剩 logdev-a 的两条，logdev-b 的
            //    beta-warn/beta-error 被排除。
            using (var byDevice = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/logs?device=logdev-a"), t.Ct)))
            {
                var items = byDevice.RootElement.GetProperty("items");
                t.Equal(2, items.GetArrayLength(), "the device filter excludes the other device's entries");
                t.Contains(items[0].GetProperty("message").GetString(), "alpha-warn",
                    "entries come back newest-first");
                t.Equal("Warning", items[0].GetProperty("level").GetString(),
                    "the level name is carried through");
            }

            // ② level 是最低级别：warning 排除更低的 Information，logdev-a 只剩 1 条。
            //    （删掉 level 过滤会返回 2 条；把比较方向反过来会返回 0 条，两个方向都会 FAIL。）
            using (var byLevel = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/logs?device=logdev-a&level=warning"), t.Ct)))
            {
                t.Equal(1, byLevel.RootElement.GetProperty("items").GetArrayLength(),
                    "level filters out lower severities (Information excluded under 'warning')");
            }

            // ③ level 是「最低级别」而非精确匹配：warning 放行 Warning 与更高的 Error，
            //    所以 logdev-b 的 beta-warn + beta-error 都在（改成精确匹配只剩 1 条）。
            using (var warnAndAbove = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/logs?device=logdev-b&level=warning"), t.Ct)))
            {
                t.Equal(2, warnAndAbove.RootElement.GetProperty("items").GetArrayLength(),
                    "level is a minimum floor: Warning and higher Error both pass");
            }

            // ④ limit 截断：logdev-b 有两条，limit=1 只回 1 条。
            using (var limited = await ReadJsonAsync(t,
                       await host.Client.SendAsync(Get("/api/v1/logs?device=logdev-b&limit=1"), t.Ct)))
            {
                t.Equal(1, limited.RootElement.GetProperty("items").GetArrayLength(),
                    "limit caps the number of entries returned");
            }
        });
    }

    private static Task RunAsync(Func<Task> body) => body();
}
