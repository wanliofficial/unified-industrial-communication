namespace Snet.Core.subscribe;

/// <summary>
/// 订阅配置容器。命名空间照 Snet 原样（Snet.Core.subscribe），
/// 便于各 {Vendor}Data.Basics : SCData 继承。
/// </summary>
public class SubscribeData
{
    /// <summary>
    /// 单份订阅的调度参数。
    /// ChangeOut 默认 true：只在值变化时推送，避免把「没变」淹没成噪声；
    /// AllOut=true 时无视变化全量推送（调试/首帧对齐用）。
    /// </summary>
    public class SCData
    {
        /// <summary>轮询间隔（毫秒）。</summary>
        public int HandleInterval { get; set; } = 1000;

        /// <summary>仅变化时输出。</summary>
        public bool ChangeOut { get; set; } = true;

        /// <summary>全量输出（无视变化）。</summary>
        public bool AllOut { get; set; } = false;

        /// <summary>并发处理任务数。</summary>
        public int TaskNumber { get; set; } = 5;
    }
}