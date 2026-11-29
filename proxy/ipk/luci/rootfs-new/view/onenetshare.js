'use strict';
'require view';
'require ui';
'require rpc';

var actions = [
    ['start', '启动服务'],
    ['stop', '停止服务'],
    ['restart', '重启服务'],
    ['probe', '连通性探测'],
    ['rules', '安装 REDIRECT 规则'],
    ['tun', '安装 TUN'],
    ['tproxy', '安装 TPROXY'],
    ['redirect', '安装 REDIRECT'],
    ['clear', '清理规则'],
    ['counters', '清零计数器'],
    ['watchdog-start', '启用看门狗'],
    ['watchdog-stop', '停用看门狗'],
    ['log', '查看日志']
];

function notify(message, type) {
    if (ui.showNotification)
        ui.showNotification(message, type || 'info');
}

function execAction(action) {
    var exec = rpc.declare({
        object: 'file',
        method: 'exec',
        params: ['command', 'params']
    });

    return exec('/usr/lib/onenetshare/luci.sh', [action]).then(function(result) {
        if (result && result.code !== 0) {
            var message = result.stderr || result.stdout || ('exit code ' + result.code);
            throw new Error(message);
        }
        return (result && result.stdout) || '';
    });
}

return view.extend({
    render: function() {
        var output = E('pre', { 'id': 'onenetshare-status-output', 'class': 'onenetshare-status' }, '加载中...');
        var buttons = E('div', { 'class': 'onenetshare-actions' });

        function refresh() {
            return execAction('status').then(function(result) {
                output.textContent = result || '';
                return result;
            }).catch(function(error) {
                output.textContent = '状态读取失败: ' + (error && error.message ? error.message : error);
                throw error;
            });
        }

        actions.forEach(function(item) {
            buttons.appendChild(E('button', {
                'class': 'cbi-button cbi-button-action',
                'click': function() {
                    notify('正在执行: ' + item[1]);
                    return execAction(item[0]).then(function(result) {
                        output.textContent = result || output.textContent;
                        notify(item[1] + ' 完成', 'success');
                        return refresh();
                    }).catch(function(error) {
                        notify(item[1] + ' 失败: ' + (error && error.message ? error.message : error), 'error');
                    });
                }
            }, item[1]));
        });

        refresh();

        return E('div', { 'class': 'cbi-section' }, [
            E('h2', {}, 'OneNetShare'),
            E('p', {}, '透明代理与 DeviceForge 网关。安装不会自动改写转发规则；请确认服务正常后再选择接管模式。'),
            buttons,
            E('h3', {}, '状态'),
            output
        ]);
    }
});
