using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Windows.Forms;

namespace WifiHotspot
{
    // Bento 圆角卡片：Region 圆角 + 自绘背景，无黑硬边框（同色系明暗区分层级）。
    public class RoundedCard : Panel
    {
        private int _radius = Theme.RadiusCard;
        private Color _fill = Theme.BgRaised;

        public RoundedCard()
        {
            SetStyle(ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer |
                     ControlStyles.ResizeRedraw | ControlStyles.UserPaint, true);
            BackColor = Color.Transparent;
            // 面板内子控件需能显示在圆角上，保留默认（不透明由自绘覆盖）
        }

        public int Radius
        {
            get { return _radius; }
            set { _radius = value; UpdateRegion(); Invalidate(); }
        }

        public Color Fill
        {
            get { return _fill; }
            set { _fill = value; Invalidate(); }
        }

        protected override void OnResize(EventArgs e)
        {
            base.OnResize(e);
            UpdateRegion();
        }

        private void UpdateRegion()
        {
            if (Width <= 0 || Height <= 0) return;
            using (var path = RoundedRect(new Rectangle(0, 0, Width, Height), _radius))
                Region = new Region(path);
        }

        protected override void OnPaint(PaintEventArgs e)
        {
            base.OnPaint(e);
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            using (var path = RoundedRect(new Rectangle(0, 0, Width - 1, Height - 1), _radius))
            using (var brush = new SolidBrush(_fill))
                e.Graphics.FillPath(brush, path);
        }

        internal static GraphicsPath RoundedRect(Rectangle r, int radius)
        {
            var path = new GraphicsPath();
            if (radius <= 0) { path.AddRectangle(r); return path; }
            int d = radius * 2;
            path.AddArc(r.X, r.Y, d, d, 180, 90);
            path.AddArc(r.Right - d, r.Y, d, d, 270, 90);
            path.AddArc(r.Right - d, r.Bottom - d, d, d, 0, 90);
            path.AddArc(r.X, r.Bottom - d, d, d, 90, 90);
            path.CloseFigure();
            return path;
        }
    }

    // 胶囊状态 Badge：克制语义色（低饱和底 + 同色文字），替代大红裸文字。
    // 继承 Label 以便与现有字段类型（Label）和 SetState 的 as 转换兼容。
    public class BadgeLabel : Label
    {
        private Color _badgeColor = Theme.Disabled;
        private Color _badgeBack = Theme.DisabledSoft;

        public BadgeLabel()
        {
            SetStyle(ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer |
                     ControlStyles.ResizeRedraw | ControlStyles.UserPaint | ControlStyles.SupportsTransparentBackColor, true);
            BackColor = Color.Transparent;
            Font = Theme.FontBold;
            Size = new Size(96, 26);
        }

        public Color BadgeColor
        {
            get { return _badgeColor; }
            set { _badgeColor = value; Invalidate(); }
        }

        public Color BadgeBack
        {
            get { return _badgeBack; }
            set { _badgeBack = value; Invalidate(); }
        }

        // 设置语义状态（颜色 + 背景）
        public void SetHealth(string text, Color fg, Color bg)
        {
            Text = text;
            BadgeColor = fg;
            BadgeBack = bg;
        }

        protected override void OnPaint(PaintEventArgs e)
        {
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            var r = new Rectangle(0, 0, Width - 1, Height - 1);
            using (var path = RoundedCard.RoundedRect(r, Math.Min(Height, Theme.RadiusBadge)))
            using (var brush = new SolidBrush(_badgeBack))
                e.Graphics.FillPath(brush, path);
            TextFormatFlags flags = TextFormatFlags.VerticalCenter | TextFormatFlags.EndEllipsis;
            switch (TextAlign)
            {
                case ContentAlignment.MiddleRight:
                case ContentAlignment.TopRight:
                case ContentAlignment.BottomRight:
                    flags |= TextFormatFlags.Right; break;
                case ContentAlignment.MiddleLeft:
                case ContentAlignment.TopLeft:
                case ContentAlignment.BottomLeft:
                    flags |= TextFormatFlags.Left; break;
                default:
                    flags |= TextFormatFlags.HorizontalCenter; break;
            }
            TextRenderer.DrawText(e.Graphics, Text, Font, r, _badgeColor, flags);
        }
    }
}
