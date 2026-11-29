'use strict';
'require view';
'require ui';
'require rpc';
'require uci';

function execAction(action) {
    var exec = rpc.declare({
        object: 'file',
        method: 'exec',
        params: ['command', 'params']
    });

    return exec('/usr/lib/onenetshare/luci.sh', [action]).then(function(result) {
        if (result && result.code !== 0)
            throw new Error(result.stderr || result.stdout || ('exit code ' + result.code));
        return (result && result.stdout) || '';
    });
}

function writeFile(path, data) {
    var write = rpc.declare({
        object: 'file',
        method: 'write',
        params: ['path', 'data']
    });

    return write(path, data).then(function(result) {
        if (result && result.code !== 0)
            throw new Error(result.stderr || result.stdout || ('exit code ' + result.code));
        return result;
    });
}

function levelClass(level) {
    if (level === 'warn') return 'label warning';
    if (level === 'ok') return 'label notice';
    return 'label important';
}

return view.extend({
    load: function() {
        return uci.load('hotspot-proxy');
    },

    render: function() {
        var badge = E('span', { 'class': 'label important' }, '加载中...');
        var summary = E('p', { 'class': 'onenetshare-campus-summary' }, '正在汇总识别证据...');
        var updated = E('small', { 'class': 'onenetshare-campus-updated' }, '');
        var tbody = E('tbody', {}, '');
        var evidence = E('pre', { 'class': 'onenetshare-campus-evidence' }, '暂无证据日志');
        var buttons = E('div', { 'class': 'onenetshare-actions' });
        var authBadge = E('span', { 'class': 'label important' }, '自动认证：未读取');
        var authSummary = E('p', { 'class': 'onenetshare-campus-summary' }, '正在读取自动认证状态...');
        var authButtons = E('div', { 'class': 'onenetshare-actions' });
        var credUser = E('input', { 'type': 'text', 'placeholder': '校园网账号' });
        var credPassword = E('input', { 'type': 'password', 'placeholder': '校园网密码' });
        var credChannel = E('select', {}, [1, 2, 3, 4, 5].map(function(value) {
            return E('option', { 'value': String(value) }, String(value));
        }));
        var credMark = E('input', { 'type': 'text', 'placeholder': '可选，如 0x100' });
        var credAccounts = E('textarea', { 'rows': '4', 'placeholder': '[{"username":"账号","password":"密码","channel":3}]' });
        var credEnable = E('input', { 'type': 'checkbox', 'checked': uci.get('hotspot-proxy', 'campus_auth', 'enabled') === '1' });
        var credHint = E('small', { 'class': 'onenetshare-campus-updated' }, '');

        function refresh() {
            return execAction('recognition').then(function(result) {
                var data = JSON.parse(result || '{}');
                var level = data.status === '疑似已识别' ? 'warning' : (data.status === '证据不足' ? 'important' : 'notice');
                badge.className = 'label ' + level;
                badge.textContent = data.status || '未知';
                summary.textContent = data.summary || '';
                updated.textContent = data.updated ? ('更新时间：' + data.updated) : '';

                tbody.innerHTML = '';
                (data.signals || []).forEach(function(signal) {
                    tbody.appendChild(E('tr', {}, [
                        E('td', {}, signal.name || ''),
                        E('td', {}, E('span', { 'class': levelClass(signal.level) }, signal.value || '')),
                        E('td', {}, signal.detail || '')
                    ]));
                });

                evidence.textContent = data.evidence || '暂无证据日志';
                return data;
            }).catch(function(error) {
                badge.className = 'label warning';
                badge.textContent = '读取失败';
                summary.textContent = '识别证据读取失败：' + (error && error.message ? error.message : error);
                throw error;
            });
        }

        function refreshAuth() {
            return execAction('campus-auth-status').then(function(result) {
                var data = JSON.parse(result || '{}');
                var level = data.status === '认证中' ? 'notice' : (data.enabled === '1' ? 'warning' : 'important');
                authBadge.className = 'label ' + level;
                authBadge.textContent = '自动认证：' + (data.status || '未知');
                authSummary.textContent = data.detail || '';
                return data;
            }).catch(function(error) {
                authBadge.className = 'label warning';
                authBadge.textContent = '自动认证：读取失败';
                authSummary.textContent = '自动认证状态读取失败：' + (error && error.message ? error.message : error);
                throw error;
            });
        }

        function saveCredentials() {
            var accounts;
            var raw = credAccounts.value.trim();
            if (raw) {
                try {
                    accounts = JSON.parse(raw);
                    if (!Array.isArray(accounts) || !accounts.length)
                        throw new Error('账号 JSON 必须是非空数组');
                } catch (error) {
                    credHint.textContent = '账号 JSON 无效：' + (error && error.message ? error.message : error);
                    return;
                }
            } else {
                var username = credUser.value.trim();
                var password = credPassword.value;
                if (!username || !password) {
                    credHint.textContent = '请填写账号和密码，或提供账号 JSON';
                    return;
                }
                accounts = [{
                    username: username,
                    password: password,
                    channel: parseInt(credChannel.value, 10) || 1,
                    mark: credMark.value.trim(),
                    time_windows: []
                }];
            }

            var config = {
                enabled: true,
                web_external_acc: false,
                log_lv: 4,
                log_dir: './',
                conn_timeout: 10,
                op_timeout: 15,
                web_port: 8888,
                probe_hosts: [
                    { host: 'connectivitycheck.platform.hicloud.com', ips: ['183.61.185.93', '125.88.255.53'] },
                    { host: 'connect.rom.miui.com', ips: ['202.69.4.32', '220.181.104.183'] }
                ],
                accounts: accounts
            };

            return execAction('campus-auth-prepare')
                .then(function() {
                    return writeFile('/var/run/onenetshare/campus-auth/credentials.json', JSON.stringify(config));
                })
                .then(function() {
                    return execAction('campus-auth-save');
                })
                .then(function(result) {
                    if (credEnable.checked) {
                        uci.set('hotspot-proxy', 'campus_auth', 'enabled', '1');
                        return uci.save().then(function() {
                            return uci.apply();
                        }).then(function() {
                            return result;
                        });
                    }
                    return result;
                })
                .then(function(result) {
                    credHint.textContent = result || '凭据已加密保存';
                    credPassword.value = '';
                    return refreshAuth();
                })
                .catch(function(error) {
                    credHint.textContent = '保存失败：' + (error && error.message ? error.message : error);
                });
        }

        [
            ['campus-auth-start', '启动自动认证'],
            ['campus-auth-stop', '停止自动认证'],
            ['campus-auth-restart', '重启自动认证'],
            ['campus-auth-log', '查看认证日志']
        ].forEach(function(item) {
            authButtons.appendChild(E('button', {
                'class': 'cbi-button cbi-button-action',
                'click': function() {
                    return execAction(item[0]).then(function(result) {
                        if (item[0] === 'campus-auth-log' && result) evidence.textContent = result;
                        return refreshAuth();
                    }).catch(function(error) {
                        ui.showNotification(item[1] + ' 失败：' + (error && error.message ? error.message : error), 'error');
                    });
                }
            }, item[1]));
        });

        [
            ['refresh', '刷新识别状态'],
            ['probe', '连通性探测'],
            ['log', '查看服务日志']
        ].forEach(function(item) {
            buttons.appendChild(E('button', {
                'class': 'cbi-button cbi-button-action',
                'click': function() {
                    return execAction(item[0]).then(function(result) {
                        if (item[0] !== 'refresh' && result) evidence.textContent = result;
                        return refresh();
                    }).catch(function(error) {
                        ui.showNotification(item[1] + ' 失败：' + (error && error.message ? error.message : error), 'error');
                    });
                }
            }, item[1]));
        });

        refresh();
        refreshAuth();

        return E('div', { 'class': 'cbi-section' }, [
            E('h2', {}, '校园网识别验证'),
            E('p', {}, '这里显示的是启发式证据汇总，不是校园网主动广播的识别结果。命中证据表示校园网可能已识别到共享/代理；未命中只表示当前没有观察到证据。'),
            E('div', {}, [badge, ' ', updated]),
            summary,
            buttons,
            E('h3', {}, '校园网自动认证'),
            E('p', {}, 'APK 已内置 ESurfingClient 客户端；凭据文件加密保存，仅在运行时解密到 tmpfs。'),
            E('div', {}, [authBadge]),
            authSummary,
            authButtons,
            E('div', { 'class': 'cbi-section' }, [
                E('label', {}, '校园网账号'),
                credUser,
                E('label', {}, '校园网密码'),
                credPassword,
                E('label', {}, '认证通道'),
                credChannel,
                E('label', {}, '标记值（可选）'),
                credMark,
                E('label', {}, '账号 JSON（可选，填写后覆盖上方单账号）'),
                credAccounts,
                E('label', {}, [credEnable, ' 保存后启用自动认证']),
                E('button', { 'class': 'cbi-button cbi-button-positive', 'click': saveCredentials }, '加密保存凭据'),
                credHint
            ]),
            E('h3', {}, '识别证据'),
            E('table', { 'class': 'cbi-section-table' }, [
                E('thead', {}, E('tr', {}, [
                    E('th', {}, '检查项'),
                    E('th', {}, '结果'),
                    E('th', {}, '说明')
                ])),
                tbody
            ]),
            E('h3', {}, '证据日志'),
            evidence
        ]);
    }
});
