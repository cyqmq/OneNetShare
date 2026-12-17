using System;
using System.Globalization;
using System.Windows.Data;

namespace WifiHotspot
{
    // 布尔取反转换器（IsEnabled 绑定用：TUN 启用时禁用网络层归一化）
    public class InvertBoolConverter : IValueConverter
    {
        public object Convert(object value, Type targetType, object parameter, CultureInfo culture)
        {
            return !(value is bool b && b);
        }

        public object ConvertBack(object value, Type targetType, object parameter, CultureInfo culture)
        {
            return !(value is bool b && b);
        }
    }
}
