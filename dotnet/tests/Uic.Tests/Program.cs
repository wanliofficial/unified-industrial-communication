using Uic.Tests;

// 自包含测试入口。
//
// 不依赖任何第三方测试框架：
//   dotnet run --project tests/Uic.Tests
//   dotnet run --project tests/Uic.Tests -- --filter planner
//   dotnet run --project tests/Uic.Tests -- --opcua
//
// 需要外部资源的用例（目前只有 OPC UA，要起端点并生成证书）默认跳过，
// 用 --opcua 显式开启：CI 上跑得慢，本地跑得通才是它存在的意义。

var tests = new List<TestCase>();

try
{
    GoldenTests.Register(tests);
}
catch (Exception ex) when (ex is DirectoryNotFoundException or InvalidDataException)
{
    Console.Error.WriteLine("cannot load the golden corpus: " + ex.Message);
    Console.Error.WriteLine("run from the repository (the fixtures live in dotnet/testdata/golden).");
    return 2;
}

CodecTests.Register(tests);
AddressTextTests.Register(tests);
PipelineTests.Register(tests);
EngineTests.Register(tests);
VirtualDaqTests.Register(tests);
VirtualFactoryTests.Register(tests);
DaqSchedulerTests.Register(tests);
ScheduleTests.Register(tests);
SdkTests.Register(tests);
DaqRegistryTests.Register(tests);
DaqSessionTests.Register(tests);
HostTests.Register(tests);
OutboxTests.Register(tests);
FaultTests.Register(tests);
LifecycleTests.Register(tests);
ShutdownTests.Register(tests);
ConfigStoreTests.Register(tests);
HistoryTests.Register(tests);
JsonTests.Register(tests);
ObsTests.Register(tests);
AuditTests.Register(tests);
AuthTests.Register(tests);
LimiterTests.Register(tests);
LoopbackTests.Register(tests);
ModbusVariantTests.Register(tests);
ModbusProfileTests.Register(tests);
ModbusProfileLoopbackTests.Register(tests);
S7CodecTests.Register(tests);
S7LoopbackTests.Register(tests);
FetchWriteCodecTests.Register(tests);
FetchWriteLoopbackTests.Register(tests);
McCodecTests.Register(tests);
McAsciiCodecTests.Register(tests);
McProfileTests.Register(tests);
McBasicsTests.Register(tests);
McSlaveTests.Register(tests);
McLoopbackTests.Register(tests);
McSimModeTests.Register(tests);
Mc1eCodecTests.Register(tests);
Mc1eLoopbackTests.Register(tests);
Mc1eAsciiCodecTests.Register(tests);
Mc1eAsciiLoopbackTests.Register(tests);
Mc1cCodecTests.Register(tests);
Mc1cLoopbackTests.Register(tests);
Mc1cCodecFormat4Tests.Register(tests);
Mc1cFormat4LoopbackTests.Register(tests);
InovanceComputerLinkTests.Register(tests);
InovanceComputerLinkLoopbackTests.Register(tests);
Df1CodecTests.Register(tests);
Df1LoopbackTests.Register(tests);
PpiCodecTests.Register(tests);
PpiLoopbackTests.Register(tests);
Mc4eCodecTests.Register(tests);
Mc4eLoopbackTests.Register(tests);
EipAddressTests.Register(tests);
EipCodecTests.Register(tests);
EipConnectionCodecTests.Register(tests);
CipBatchCodecTests.Register(tests);
ValueStructTests.Register(tests);
CipStructCodecTests.Register(tests);
CipSymbolTreeTests.Register(tests);
AcdArchiveTests.Register(tests);
CipMessageTests.Register(tests);
EipDriverTests.Register(tests);
        EipSlaveTests.Register(tests);
        EipCipLoopbackTests.Register(tests);
        OmronCipAddressTests.Register(tests);
        OmronCipCodecTests.Register(tests);
        OmronCipLoopbackTests.Register(tests);
BacnetCodecTests.Register(tests);
BacnetLoopbackTests.Register(tests);
BacnetSimModeTests.Register(tests);
FinsAddressTests.Register(tests);
FinsCodecTests.Register(tests);
FinsBasicsTests.Register(tests);
FinsSlaveTests.Register(tests);
FinsLoopbackTests.Register(tests);
FinsSimModeTests.Register(tests);
HostLinkCodecTests.Register(tests);
HostLinkBasicsTests.Register(tests);
HostLinkSlaveTests.Register(tests);
HostLinkLoopbackTests.Register(tests);
HostLinkSerialTests.Register(tests);
AdsCodecTests.Register(tests);
AdsCommandsTests.Register(tests);
AdsSymbolAddressTests.Register(tests);
AdsBasicsTests.Register(tests);
AdsDriverTests.Register(tests);
AdsLoopbackTests.Register(tests);
AdsSimModeTests.Register(tests);
Iec104FrameTests.Register(tests);
Iec104AsduTests.Register(tests);
Iec104TimeQualityTests.Register(tests);
Iec104AddressTests.Register(tests);
Iec104BasicsTests.Register(tests);
Iec104LoopbackTests.Register(tests);
Iec104ReadTests.Register(tests);
Iec104WriteTests.Register(tests);
Iec104SlaveTests.Register(tests);
Iec104SimModeTests.Register(tests);
SerialTests.Register(tests);
MqttTests.Register(tests);
MqttDriverTests.Register(tests);
MqttCommandTests.Register(tests);
ConfigFeatureTests.Register(tests);
SecretTests.Register(tests);
TlsTests.Register(tests);
ContractTests.Register(tests);
SseHubTests.Register(tests);
OpcUaClientTests.Register(tests);
OpcUaServerOptionsTests.Register(tests);
OpcUaClientLoopbackTests.Register(tests);
OpcUaTests.Register(tests);

return await TestRunner.RunAsync(tests, args);
