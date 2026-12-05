using Uic.Tests;

// Snet 隔离测试入口。
//
//   dotnet run --project tests/Uic.Snet.Tests
//   dotnet run --project tests/Uic.Snet.Tests -- --filter snet
//
// 运行器源码通过 csproj 的 Compile Link 从 Uic.Tests 链接进来，
// 与引擎测试共用同一份实现，但不构建、不感知 Uic.Tests 的其它用例。

var tests = new List<TestCase>();
Snet.PlaceholderTests.Register(tests);
Snet.EnumsTests.Register(tests);
Snet.EventTests.Register(tests);
Snet.ResultTests.Register(tests);
Snet.AddressTests.Register(tests);
Snet.ConfigTests.Register(tests);
Snet.ConverterTests.Register(tests);
Snet.ResultDataTests.Register(tests);
Snet.InterfaceTests.Register(tests);
Snet.CoreUnifyTests.Register(tests);
Snet.DaqAbstractTests.Register(tests);
Snet.AddressHandlerTests.Register(tests);
Snet.PackerTests.Register(tests);
Snet.FullProbeTests.Register(tests);
return await TestRunner.RunAsync(tests, args);