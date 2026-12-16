using System.Drawing;

namespace WifiHotspot
{
    // Dark Tonal Console — 严格同源冷青体系（用户指定色表）
    // 层级用背景明暗区分；异常/未知用冰蓝/灰蓝/低饱和琥珀胶囊，无大红。
    internal static class Theme
    {
        // 页面 / 卡片 / 内嵌（同源冷青，明暗分层）
        public static readonly Color BgBase = ColorTranslator.FromHtml("#0B1214");      // 整页背景
        public static readonly Color BgSurface = ColorTranslator.FromHtml("#0B1214");   // 页面底（同底色）
        public static readonly Color BgRaised = ColorTranslator.FromHtml("#142226");    // 卡片底色
        public static readonly Color BgRaisedHover = ColorTranslator.FromHtml("#1C2E33"); // 卡片次级/内嵌
        public static readonly Color BgSunken = ColorTranslator.FromHtml("#1C2E33");    // 输入框/内凹

        // Hero（顶部冰蓝卡）
        public static readonly Color HeroBg = ColorTranslator.FromHtml("#BFD6FF");
        public static readonly Color HeroBadge = ColorTranslator.FromHtml("#A2BEEB");
        public static readonly Color HeroText = ColorTranslator.FromHtml("#142D4C");

        // 文字层级
        public static readonly Color TextPrimary = ColorTranslator.FromHtml("#F0F6F8");   // 主文字
        public static readonly Color TextSecondary = ColorTranslator.FromHtml("#8FA3A8"); // 次要
        public static readonly Color TextMuted = ColorTranslator.FromHtml("#758A90");     // 弱化等宽/状态说明
        public static readonly Color TextOnAccent = Color.FromArgb(255, 255, 255);

        // 主强调（冷青）
        public static readonly Color Accent = ColorTranslator.FromHtml("#5EC8D8");        // 主操作/选中
        public static readonly Color AccentSoft = ColorTranslator.FromHtml("#1C2E33");    // 胶囊底/选中项
        public static readonly Color AccentBorder = ColorTranslator.FromHtml("#2A4048");

        // 操作胶囊（恢复/详情）
        public static readonly Color ActionBg = ColorTranslator.FromHtml("#284047");
        public static readonly Color ActionText = ColorTranslator.FromHtml("#D7E6EA");

        // 语义色（克制、低饱和；无大红）。胶囊底用同色 ~15% 于卡片底。
        public static readonly Color Ok = ColorTranslator.FromHtml("#7FD8C0");            // 柔和青绿
        public static readonly Color OkSoft = Color.FromArgb(22, 46, 41);
        public static readonly Color Info = ColorTranslator.FromHtml("#BFD6FF");          // 冰蓝（未知/进行中）
        public static readonly Color InfoSoft = Color.FromArgb(24, 34, 52);
        public static readonly Color Warn = ColorTranslator.FromHtml("#D4B56A");          // 低饱和琥珀
        public static readonly Color WarnSoft = Color.FromArgb(44, 37, 20);
        public static readonly Color Err = ColorTranslator.FromHtml("#C9A96A");           // 低饱和琥珀（异常，不再大红）
        public static readonly Color ErrSoft = Color.FromArgb(48, 40, 22);
        public static readonly Color Disabled = ColorTranslator.FromHtml("#8FA3A8");      // 柔和灰蓝
        public static readonly Color DisabledSoft = Color.FromArgb(28, 46, 51);

        // 极细分隔线（弱化边框）
        public static readonly Color BorderSubtle = Color.FromArgb(38, 52, 58);

        // 大圆角（Bento）
        public const int RadiusCard = 24;
        public const int RadiusBadge = 12;
        public const int RadiusButton = 12;

        // 字体
        public static readonly Font FontBase = new Font("Microsoft YaHei UI", 9F, FontStyle.Regular, GraphicsUnit.Point, 134);
        public static readonly Font FontBold = new Font("Microsoft YaHei UI", 9F, FontStyle.Bold, GraphicsUnit.Point, 134);
        public static readonly Font FontTitle = new Font("Microsoft YaHei UI", 12F, FontStyle.Bold, GraphicsUnit.Point, 134);
        public static readonly Font FontHero = new Font("Microsoft YaHei UI", 16F, FontStyle.Bold, GraphicsUnit.Point, 134);
        public static readonly Font FontCardTitle = new Font("Microsoft YaHei UI", 10.5F, FontStyle.Bold, GraphicsUnit.Point, 134);
        public static readonly Font FontMono = new Font("Consolas", 9F, FontStyle.Regular, GraphicsUnit.Point, 134);
    }
}
