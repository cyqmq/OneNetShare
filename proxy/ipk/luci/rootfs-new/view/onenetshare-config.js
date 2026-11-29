'use strict';
'require view';
'require ui';
'require uci';

function uciValue(section, option, fallback) {
    var value = uci.get('hotspot-proxy', section, option);
    return value === null || value === undefined || value === '' ? fallback : value;
}

return view.extend({
    load: function() {
        return uci.load('hotspot-proxy');
    },

    render: function() {
        var enabled = E('input', { 'type': 'checkbox', 'checked': uciValue('config', 'enabled', '1') === '1' });
        var watchdog = E('input', { 'type': 'checkbox', 'checked': uciValue('config', 'watchdog', '1') === '1' });
        var dir = E('input', { 'type': 'text', 'value': uciValue('config', 'dir', '/etc/hotspot-proxy') });
        var logDir = E('input', { 'type': 'text', 'value': uciValue('config', 'log_dir', '/var/log/hotspot-proxy') });
        var interval = E('input', { 'type': 'number', 'min': '5', 'value': uciValue('config', 'watchdog_interval', '30') });
        var probeHosts = E('input', { 'type': 'text', 'value': uciValue('config', 'probe_hosts', 'connectivitycheck.platform.hicloud.com|183.61.185.93,125.88.255.53 connect.rom.miui.com|202.69.4.32,220.181.104.183') });
        var primaryIp = E('input', { 'type': 'text', 'value': uciValue('portal', 'primary_ip', '') });
        var secondaryIp = E('input', { 'type': 'text', 'value': uciValue('portal', 'secondary_ip', '') });
        var extraIps = E('input', { 'type': 'text', 'value': uciValue('portal', 'ips', '') });
        var campusEnabled = E('input', { 'type': 'checkbox', 'checked': uciValue('campus_auth', 'enabled', '0') === '1' });
        var campusCredential = E('input', { 'type': 'text', 'value': uciValue('campus_auth', 'credential_file', '/etc/hotspot-proxy/campus-auth.enc') });

        function field(label, element) {
            return E('div', { 'class': 'cbi-section' }, [
                E('label', {}, label),
                element
            ]);
        }

        function save() {
            uci.set('hotspot-proxy', 'config', 'enabled', enabled.checked ? '1' : '0');
            uci.set('hotspot-proxy', 'config', 'watchdog', watchdog.checked ? '1' : '0');
            uci.set('hotspot-proxy', 'config', 'dir', dir.value);
            uci.set('hotspot-proxy', 'config', 'log_dir', logDir.value);
            uci.set('hotspot-proxy', 'config', 'watchdog_interval', interval.value);
            uci.set('hotspot-proxy', 'config', 'probe_hosts', probeHosts.value);
            uci.set('hotspot-proxy', 'portal', 'primary_ip', primaryIp.value);
            uci.set('hotspot-proxy', 'portal', 'secondary_ip', secondaryIp.value);
            uci.set('hotspot-proxy', 'portal', 'ips', extraIps.value);
            uci.set('hotspot-proxy', 'campus_auth', 'enabled', campusEnabled.checked ? '1' : '0');
            uci.set('hotspot-proxy', 'campus_auth', 'credential_file', campusCredential.value);
            return uci.save().then(function() {
                return uci.apply();
            }).then(function() {
                ui.showNotification('配置已保存', 'success');
            }).catch(function(error) {
                ui.showNotification('配置保存失败: ' + (error && error.message ? error.message : error), 'error');
            });
        }

        return E('div', { 'class': 'cbi-section' }, [
            E('h2', {}, 'OneNetShare 运行配置'),
            E('p', {}, 'JSON 保留在配置目录中，UCI 只保存目录、开关、探测目标与 Portal 白名单。'),
            field('启用代理服务', enabled),
            field('启用看门狗', watchdog),
            field('JSON 配置目录', dir),
            field('日志目录', logDir),
            field('看门狗检查间隔（秒）', interval),
            field('探测目标（域名|IP1,IP2，空格分隔）', probeHosts),
            field('主 Portal IP', primaryIp),
            field('备用 Portal IP', secondaryIp),
            field('额外 IP（逗号或空格分隔）', extraIps),
            field('启用校园网自动认证', campusEnabled),
            field('加密凭据文件', campusCredential),
            E('button', { 'class': 'cbi-button cbi-button-positive', 'click': save }, '保存并应用')
        ]);
    }
});
