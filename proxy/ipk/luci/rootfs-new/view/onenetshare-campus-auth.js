'use strict';
'require view';
'require ui';
'require rpc';
'require uci';
'require fs';

var DEFAULT_PROBE_HOSTS = [
    { host: 'connectivitycheck.platform.hicloud.com', ips: ['183.61.185.93', '125.88.255.53'] },
    { host: 'connect.rom.miui.com', ips: ['202.69.4.32', '220.181.104.183'] }
];

var CHANNELS = [
    { value: 1, label: 'Windows' },
    { value: 2, label: 'Linux' },
    { value: 3, label: 'Android' },
    { value: 4, label: 'iOS' },
    { value: 5, label: 'MacOS' }
];

var DAYS = [
    { value: '', label: '星期' },
    { value: 'mon', label: '周一' },
    { value: 'tue', label: '周二' },
    { value: 'wed', label: '周三' },
    { value: 'thu', label: '周四' },
    { value: 'fri', label: '周五' },
    { value: 'sat', label: '周六' },
    { value: 'sun', label: '周日' }
];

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

function delay(ms) {
    return new Promise(function(resolve) {
        setTimeout(resolve, ms);
    });
}

function defaultConfig() {
    return {
        enabled: true,
        web_external_acc: false,
        log_lv: 4,
        log_dir: './',
        conn_timeout: 10,
        op_timeout: 15,
        web_port: 8888,
        probe_hosts: DEFAULT_PROBE_HOSTS.map(function(item) {
            return { host: item.host, ips: item.ips.slice() };
        }),
        accounts: []
    };
}

function normalizeAccounts(accounts) {
    return (accounts || []).filter(function(account) {
        return account && typeof account === 'object';
    }).map(function(account) {
        return {
            username: String(account.username || ''),
            password: '',
            channel: parseInt(account.channel, 10) || 1,
            mark: String(account.mark || ''),
            time_windows: Array.isArray(account.time_windows) ? account.time_windows : []
        };
    });
}

function channelLabel(channel) {
    var value = parseInt(channel, 10);
    for (var i = 0; i < CHANNELS.length; i++) {
        if (CHANNELS[i].value === value)
            return CHANNELS[i].label;
    }
    return String(channel || '(无)');
}

function timeWindowText(windows) {
    return (windows && windows.length) ? windows.length + ' 个时段' : '(不限)';
}

return view.extend({
    load: function() {
        var self = this;

        return uci.load('hotspot-proxy').then(function() {
            return fs.read('/etc/hotspot-proxy/campus-auth.meta.json').then(function(data) {
                try {
                    return JSON.parse(data);
                } catch (error) {
                    return { accounts: [] };
                }
            }).catch(function() {
                return { accounts: [] };
            });
        }).then(function(meta) {
            self.meta = meta && typeof meta === 'object' ? meta : { accounts: [] };
            return self.meta;
        });
    },

    render: function() {
        var self = this;
        var style = document.createElement('style');
        style.textContent = '\n' +
            '            .desc {\n' +
            '                font-size: 13px;\n' +
            '                margin-bottom: 5px;\n' +
            '            }\n' +
            '\n' +
            '            .modal {\n' +
            '                min-width: 90% !important;\n' +
            '            }\n';
        document.head.appendChild(style);

        self.config = defaultConfig();
        self.config.accounts = normalizeAccounts(self.meta.accounts);
        self.enabled = uci.get('hotspot-proxy', 'campus_auth', 'enabled') === '1';
        self.credentialFile = uci.get('hotspot-proxy', 'campus_auth', 'credential_file') || '/etc/hotspot-proxy/campus-auth.enc';
        self.runtimeDir = uci.get('hotspot-proxy', 'campus_auth', 'runtime_dir') || '/var/run/onenetshare/campus-auth';
        self.clientPath = uci.get('hotspot-proxy', 'campus_auth', 'client') || '/usr/lib/onenetshare/esurfingclient/esurfingclient';
        self.currentTab = 'tab1';
        self.log_autoscroll = true;

        var authBadge = E('span', { 'class': 'label important' }, '读取中...');
        var authSummary = E('p', { 'class': 'desc' }, '');
        self.authBadge = authBadge;
        self.authSummary = authSummary;
        var logArea = E('textarea', {
            'id': 'campus-auth-log-content',
            'class': 'cbi-input-textarea',
            'readonly': true,
            'rows': 20,
            'style': 'font-family: monospace; width: 100%;'
        }, '暂无日志, 或客户端未启动');

        self.advanced_container = E('div', { 'id': 'campus-auth-advanced-container', 'style': 'display: none;' }, [
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title' }, '凭据文件'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('input', { 'type': 'text', 'class': 'cbi-input-text', 'value': self.credentialFile, 'readonly': true }),
                    E('div', { 'class': 'cbi-value-description' }, '加密后的凭据文件; 密码不会回显到页面')
                ])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title' }, '运行时目录'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('input', { 'type': 'text', 'class': 'cbi-input-text', 'value': self.runtimeDir, 'readonly': true }),
                    E('div', { 'class': 'cbi-value-description' }, '明文仅解密到 tmpfs 下的 ESurfingClient.json')
                ])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title' }, '认证客户端'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('input', { 'type': 'text', 'class': 'cbi-input-text', 'value': self.clientPath, 'readonly': true }),
                    E('div', { 'class': 'cbi-value-description' }, 'APK 内置 ESurfingClient; IPK 默认使用设备上另行安装的客户端')
                ])
            ])
        ]);

        self.basic_panel = E('div', { 'id': 'campus-auth-basic-panel', 'style': 'width: 100%' }, [
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title' }, '运行状态'),
                E('div', { 'class': 'cbi-value-field' }, [authBadge, authSummary])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title' }, '启用'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('input', {
                        'type': 'checkbox',
                        'id': 'campus-auth-enabled',
                        'checked': self.enabled ? true : undefined,
                        'change': function(ev) {
                            self.enabled = ev.target.checked;
                        }
                    }),
                    E('div', { 'class': 'cbi-value-description' }, '启用 OneNetShare 校园网自动认证服务')
                ])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title' }, '日志等级'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('select', {
                        'id': 'campus-auth-log-lv',
                        'class': 'cbi-input-select',
                        'change': function(ev) {
                            self.config.log_lv = parseInt(ev.target.value, 10);
                        }
                    }, [
                        E('option', { 'value': 0, 'selected': self.config.log_lv === 0 ? true : undefined }, '0 - 关闭'),
                        E('option', { 'value': 1, 'selected': self.config.log_lv === 1 ? true : undefined }, '1 - 致命'),
                        E('option', { 'value': 2, 'selected': self.config.log_lv === 2 ? true : undefined }, '2 - 错误'),
                        E('option', { 'value': 3, 'selected': self.config.log_lv === 3 ? true : undefined }, '3 - 警告'),
                        E('option', { 'value': 4, 'selected': self.config.log_lv === 4 ? true : undefined }, '4 - 信息'),
                        E('option', { 'value': 5, 'selected': self.config.log_lv === 5 ? true : undefined }, '5 - 调试'),
                        E('option', { 'value': 6, 'selected': self.config.log_lv === 6 ? true : undefined }, '6 - 全部')
                    ]),
                    E('div', { 'class': 'cbi-value-description' }, '日志的详细程度')
                ])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title' }, '高级选项'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('input', {
                        'type': 'checkbox',
                        'id': 'campus-auth-show-advanced',
                        'change': function(ev) {
                            self.advanced_container.style.display = ev.target.checked ? '' : 'none';
                        }
                    }),
                    E('div', { 'class': 'cbi-value-description' }, '显示凭据文件、运行时目录与认证客户端路径')
                ])
            ]),
            self.advanced_container
        ]);

        self.tableBody = E('tbody', { 'class': 'tbody' }, '');
        self.accounts_panel = E('div', { 'id': 'campus-auth-accounts-panel', 'style': 'display: none' }, [
            E('h3', { 'style': 'margin-top: 0;' }, '账号设置'),
            E('table', { 'class': 'table cbi-section-table' }, [
                E('thead', { 'class': 'thead' }, [
                    E('tr', { 'class': 'tr cbi-section-table-titles' }, [
                        E('th', { 'class': 'th' }, '账号'),
                        E('th', { 'class': 'th' }, '密码'),
                        E('th', { 'class': 'th' }, '通道'),
                        E('th', { 'class': 'th' }, '标记值'),
                        E('th', { 'class': 'th' }, '时间控制'),
                        E('th', { 'class': 'th', 'style': 'width: 135px;' }, '')
                    ])
                ]),
                self.tableBody
            ]),
            E('button', {
                'class': 'cbi-button cbi-button-add',
                'style': 'margin: 10px; margin-left: 15px;',
                'click': function() {
                    self.showAccountModal(self.config.accounts.length);
                }
            }, '添加'),
            E('div', { 'class': 'cbi-value-description', 'style': 'margin-left: 15px;' }, '密码不会回显; 编辑或再次保存时需重新输入密码')
        ]);

        self.log_panel = E('div', { 'id': 'campus-auth-log-panel', 'style': 'display: none' }, [
            E('h3', { 'style': 'margin-top: 0;' }, '日志查看'),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title' }, '认证日志'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('button', { 'class': 'cbi-button cbi-button-action', 'click': function() { return self.loadLog(); } }, '刷新'),
                    ' ',
                    E('button', { 'class': 'cbi-button cbi-button-neutral', 'click': function() { self.downloadLog(logArea); } }, '下载')
                ])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title' }, '日志置底'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('input', {
                        'type': 'checkbox',
                        'checked': true,
                        'change': function(ev) {
                            self.log_autoscroll = ev.target.checked;
                            if (self.log_autoscroll)
                                self.scrollLogToBottom(logArea);
                        }
                    }),
                    E('div', { 'class': 'cbi-value-description' }, '开启后日志有更新将会自动置底')
                ])
            ]),
            E('div', { 'class': 'cbi-section', 'style': 'margin-top: 10px;' }, [logArea])
        ]);

        self.tabItems = [
            E('li', { 'class': 'cbi-tab', 'click': function() { self.switchTab('tab1'); } }, E('a', {}, '常规')),
            E('li', { 'class': 'cbi-tab-disabled', 'click': function() { self.switchTab('tab2'); } }, E('a', {}, '账号')),
            E('li', { 'class': 'cbi-tab-disabled', 'click': function() { self.switchTab('tab3'); } }, E('a', {}, '日志'))
        ];

        self.refreshAccounts();
        self.loadStatus(authBadge, authSummary);

        return [
            E('div', { 'class': 'cbi-section' }, [
                E('h2', {}, '校园网自动认证')
            ]),
            E('div', { 'style': 'margin-left: 25px;' }, [
                E('p', { 'class': 'desc' }, '用于配置 OneNetShare 的 ESurfing 校园网自动认证'),
                E('p', { 'class': 'desc' }, '账号密码与原电信认证程序的账号密码相同'),
                E('p', { 'class': 'desc' }, '凭据使用 AES-256-CBC/PBKDF2 加密保存, 明文仅在运行时解密到 tmpfs'),
                E('p', { 'class': 'desc' }, '> Client by BadGhost, integrated by OneNetShare')
            ]),
            E('div', { 'class': 'cbi-section' }, [
                E('ul', { 'class': 'cbi-tabmenu' }, self.tabItems),
                self.basic_panel,
                self.accounts_panel,
                self.log_panel
            ]),
            E('div', { 'style': 'text-align: right; margin-top: 20px; padding: 10px;' }, [
                E('button', { 'class': 'cbi-button cbi-button-action', 'click': function() { return self.runAction('campus-auth-start', authBadge, authSummary); } }, '启动'),
                ' ',
                E('button', { 'class': 'cbi-button cbi-button-neutral', 'click': function() { return self.runAction('campus-auth-stop', authBadge, authSummary); } }, '停止'),
                ' ',
                E('button', { 'class': 'cbi-button cbi-button-action', 'click': function() { return self.runAction('campus-auth-restart', authBadge, authSummary); } }, '重启')
            ])
        ];
    },

    showNotification: function(message, type) {
        var suffix = '';
        if (type === 'info')
            suffix = ' ~(￣▽￣~)~';
        else if (type === 'success')
            suffix = ' ≧∇≦';
        else if (type === 'error')
            suffix = ' >_<';
        ui.showNotification(message + suffix, type || 'info');
    },

    loadStatus: function(badge, summary) {
        var self = this;
        badge = badge || self.authBadge;
        summary = summary || self.authSummary;
        if (!badge || !summary)
            return;

        return execAction('campus-auth-status').then(function(result) {
            var data = JSON.parse(result || '{}');
            var level = data.status === '认证中' ? 'notice' : (data.enabled === '1' ? 'warning' : 'important');
            badge.className = 'label ' + level;
            badge.textContent = '自动认证：' + (data.status || '未知');
            summary.textContent = data.detail || '';
            return data;
        }).catch(function(error) {
            badge.className = 'label warning';
            badge.textContent = '自动认证：读取失败';
            summary.textContent = (error && error.message ? error.message : error);
        });
    },

    runAction: function(action, badge, summary) {
        var self = this;
        var label = action === 'campus-auth-start' ? '启动' : (action === 'campus-auth-stop' ? '停止' : '重启');

        self.showNotification(label + '中', 'info');
        return execAction(action).then(function() {
            self.showNotification(label + '成功', 'success');
            return self.loadStatus(badge, summary);
        }).catch(function(error) {
            self.showNotification(label + '失败: ' + (error && error.message ? error.message : error), 'error');
        });
    },

    refreshAccounts: function() {
        var self = this;

        self.tableBody.innerHTML = '';
        self.config.accounts.forEach(function(account, index) {
            self.tableBody.appendChild(E('tr', { 'class': 'tr', 'data-index': index }, [
                E('td', { 'class': 'td' }, account.username || '(无)'),
                E('td', { 'class': 'td' }, account.password ? '******' : '(需重新输入)'),
                E('td', { 'class': 'td' }, channelLabel(account.channel)),
                E('td', { 'class': 'td' }, account.mark || '(无)'),
                E('td', { 'class': 'td' }, timeWindowText(account.time_windows)),
                E('td', { 'class': 'td' }, [
                    E('button', { 'class': 'cbi-button cbi-button-edit', 'click': function() { self.showAccountModal(index); } }, '编辑'),
                    ' ',
                    E('button', { 'class': 'cbi-button cbi-button-remove', 'click': function() {
                        self.config.accounts.splice(index, 1);
                        self.refreshAccounts();
                    } }, '删除')
                ])
            ]));
        });
    },

    defaultEditTimeWindow: function() {
        return { startDay: '', startTime: '', endDay: '', endTime: '' };
    },

    timeWindowsToEdit: function(windows) {
        return (windows || []).map(function(window) {
            var startParts = String(window.start || '').split(' ');
            var endParts = String(window.end || '').split(' ');
            return {
                startDay: startParts[0] || '',
                startTime: startParts[1] || '',
                endDay: endParts[0] || '',
                endTime: endParts[1] || ''
            };
        });
    },

    editToTimeWindows: function(editWindows) {
        var windows = [];
        for (var i = 0; i < editWindows.length; i++) {
            var edit = editWindows[i];
            if (!edit.startDay || !edit.startTime || !edit.endDay || !edit.endTime)
                throw new Error('存在未填写完整的时间段，请补全或删除该时间段');
            var start = edit.startDay.toLowerCase() + ' ' + edit.startTime;
            var end = edit.endDay.toLowerCase() + ' ' + edit.endTime;
            if (start === end)
                throw new Error('时间段开始和结束不能相同：' + start);
            windows.push({ start: start, end: end });
        }
        return windows;
    },

    createDaySelect: function(id, selected) {
        return E('select', { 'id': id, 'class': 'cbi-input-select' }, DAYS.map(function(day) {
            return E('option', { 'value': day.value, 'selected': selected === day.value ? true : undefined }, day.label);
        }));
    },

    renderTimeWindows: function() {
        var self = this;
        var container = document.getElementById('campus-auth-time-windows-container');
        if (!container)
            return;
        container.innerHTML = '';
        self.currentTimeWindows.forEach(function(edit, index) {
            container.appendChild(E('div', { 'style': 'display:flex; flex-wrap:wrap; gap:8px; align-items:center; margin-top:8px;' }, [
                E('span', {}, '开始'),
                self.createDaySelect('campus-auth-tw-start-day-' + index, edit.startDay),
                E('input', { 'type': 'time', 'id': 'campus-auth-tw-start-time-' + index, 'class': 'cbi-input-text', 'value': edit.startTime }),
                E('span', {}, '结束'),
                self.createDaySelect('campus-auth-tw-end-day-' + index, edit.endDay),
                E('input', { 'type': 'time', 'id': 'campus-auth-tw-end-time-' + index, 'class': 'cbi-input-text', 'value': edit.endTime }),
                E('button', { 'class': 'cbi-button cbi-button-remove', 'click': function() {
                    self.currentTimeWindows.splice(index, 1);
                    self.renderTimeWindows();
                } }, '删除')
            ]));
        });
    },

    addTimeWindow: function() {
        var self = this;
        if (self.currentTimeWindows.length >= 16) {
            self.showNotification('最多支持 16 个时间段', 'error');
            return;
        }
        self.currentTimeWindows.push(self.defaultEditTimeWindow());
        self.renderTimeWindows();
    },

    showAccountModal: function(index) {
        var self = this;
        var addMode = index >= self.config.accounts.length;
        var account = addMode ? {
            username: '',
            password: '',
            channel: 3,
            mark: '',
            time_windows: []
        } : self.config.accounts[index];

        self.currentTimeWindows = self.timeWindowsToEdit(account.time_windows);

        var modal = L.showModal('编辑账号', [
            E('div', { 'class': 'cbi-value', 'style': 'margin-top: 25px;' }, [
                E('label', { 'class': 'cbi-value-title', 'style': 'margin-top: 10px;' }, '*账号'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('input', { 'type': 'text', 'class': 'cbi-input-text', 'id': 'campus-auth-edit-username', 'value': account.username, 'placeholder': '请输入账号' }),
                    E('div', { 'class': 'cbi-value-description' }, '和官方认证程序的账号相同')
                ])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title', 'style': 'margin-top: 10px;' }, '*密码'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('input', { 'type': 'password', 'class': 'cbi-input-text', 'id': 'campus-auth-edit-password', 'value': '', 'placeholder': '请输入密码' }),
                    E('div', { 'class': 'cbi-value-description' }, '密码不回显; 编辑或再次保存时需重新输入')
                ])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title', 'style': 'margin-top: 10px;' }, '*通道'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('select', { 'id': 'campus-auth-edit-channel', 'class': 'cbi-input-select' }, CHANNELS.map(function(item) {
                        return E('option', {
                            'value': item.value,
                            'selected': parseInt(account.channel, 10) === item.value ? true : undefined
                        }, item.label);
                    })),
                    E('div', { 'class': 'cbi-value-description' }, '选择账号的认证通道')
                ])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title', 'style': 'margin-top: 10px;' }, '标记值'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('input', { 'type': 'text', 'class': 'cbi-input-text', 'id': 'campus-auth-edit-mark', 'value': account.mark, 'placeholder': '请输入标记值' }),
                    E('div', { 'class': 'cbi-value-description' }, [
                        '可选项, 用于 MWAN 多路区分',
                        E('br'),
                        '十六进制数, 以 0x 开头, 例如 0x100'
                    ])
                ])
            ]),
            E('div', { 'class': 'cbi-value' }, [
                E('label', { 'class': 'cbi-value-title', 'style': 'margin-top: 10px;' }, '时间控制'),
                E('div', { 'class': 'cbi-value-field' }, [
                    E('div', { 'id': 'campus-auth-time-windows-container' }),
                    E('button', { 'class': 'cbi-button cbi-button-add', 'click': function() { self.addTimeWindow(); } }, '添加时间段'),
                    E('div', { 'class': 'cbi-value-description' }, '未设置时间段 = 不限制')
                ])
            ]),
            E('div', { 'style': 'text-align: right; margin-top: 20px; padding-top: 10px;' }, [
                E('button', { 'class': 'cbi-button cbi-button-neutral', 'click': function() { L.hideModal(); } }, '关闭'),
                ' ',
                E('button', { 'class': 'cbi-button cbi-button-apply', 'click': function() {
                    var editWindows = [];
                    for (var i = 0; i < self.currentTimeWindows.length; i++) {
                        editWindows.push({
                            startDay: document.getElementById('campus-auth-tw-start-day-' + i).value,
                            startTime: document.getElementById('campus-auth-tw-start-time-' + i).value,
                            endDay: document.getElementById('campus-auth-tw-end-day-' + i).value,
                            endTime: document.getElementById('campus-auth-tw-end-time-' + i).value
                        });
                    }
                    var timeWindows;
                    try {
                        timeWindows = self.editToTimeWindows(editWindows);
                    } catch (error) {
                        self.showNotification(error.message, 'error');
                        return;
                    }
                    var username = document.getElementById('campus-auth-edit-username').value.trim();
                    var password = document.getElementById('campus-auth-edit-password').value;
                    var channel = parseInt(document.getElementById('campus-auth-edit-channel').value, 10);
                    var mark = document.getElementById('campus-auth-edit-mark').value.trim();
                    if (!username || !password) {
                        self.showNotification('账号和密码不能为空', 'error');
                        return;
                    }
                    var edited = {
                        username: username,
                        password: password,
                        channel: channel,
                        mark: mark,
                        time_windows: timeWindows
                    };
                    if (addMode)
                        self.config.accounts.push(edited);
                    else
                        self.config.accounts[index] = edited;
                    self.refreshAccounts();
                    L.hideModal();
                } }, '保存')
            ])
        ]);
        setTimeout(function() { self.renderTimeWindows(); }, 0);
    },

    buildConfig: function() {
        var config = defaultConfig();
        config.enabled = true;
        config.log_lv = this.config.log_lv;
        config.accounts = this.config.accounts.map(function(account) {
            return {
                username: account.username,
                password: account.password,
                channel: parseInt(account.channel, 10) || 1,
                mark: account.mark || '',
                time_windows: account.time_windows || []
            };
        });
        return config;
    },

    buildMetadata: function() {
        return {
            accounts: this.config.accounts.map(function(account) {
                return {
                    username: account.username,
                    channel: parseInt(account.channel, 10) || 1,
                    mark: account.mark || '',
                    time_windows: account.time_windows || []
                };
            })
        };
    },

    handleSave: function(ev) {
        return this.saveConfig(false);
    },

    handleSaveApply: function(ev, mode) {
        return this.saveConfig(true);
    },

    handleReset: function(ev) {
        return this.showResetModal();
    },

    saveConfig: function(apply) {
        var self = this;
        var config = self.buildConfig();
        var metadata = self.buildMetadata();

        if (!config.accounts.length) {
            self.showNotification('至少需要添加一个账号', 'error');
            return;
        }
        for (var i = 0; i < config.accounts.length; i++) {
            if (!config.accounts[i].username || !config.accounts[i].password) {
                self.showNotification('账号 ' + (i + 1) + ' 缺少账号或密码', 'error');
                return;
            }
        }

        self.showNotification(apply ? '保存并应用配置中' : '保存配置中', 'info');
        return execAction('campus-auth-prepare')
            .then(function() {
                return writeFile('/etc/hotspot-proxy/campus-auth.meta.json', JSON.stringify(metadata));
            })
            .then(function() {
                return writeFile(self.runtimeDir + '/credentials.json', JSON.stringify(config));
            })
            .then(function() {
                return execAction('campus-auth-save');
            })
            .then(function() {
                return execAction(self.enabled ? 'campus-auth-enable' : 'campus-auth-disable');
            })
            .then(function() {
                if (!apply)
                    return null;
                return execAction('campus-auth-restart').then(function() {
                    return delay(2000);
                });
            })
            .then(function() {
                self.config.accounts.forEach(function(account) { account.password = ''; });
                self.refreshAccounts();
                self.showNotification(apply ? '配置已保存并应用，服务已重启' : '配置已保存', 'success');
                self.meta = metadata;
                return self.loadStatus(self.authBadge, self.authSummary);
            })
            .catch(function(error) {
                self.showNotification('操作失败: ' + (error && error.message ? error.message : error), 'error');
            });
    },

    showResetModal: function() {
        var self = this;

        var modal = L.showModal('重置配置', [
            E('p', {
                'style': 'color: red; margin-top: 30px; font-size: 20px; font-weight: bold; text-align: center;'
            }, '确定要重置账号配置吗? ∑(°Д°) 此操作不可逆!'),
            E('div', { 'style': 'text-align: right; margin-top: 20px; padding-top: 10px;' }, [
                E('button', { 'class': 'cbi-button cbi-button-neutral', 'click': function() { L.hideModal(); } }, '取消'),
                ' ',
                E('button', { 'class': 'cbi-button cbi-button-reset', 'click': function() {
                    self.config = defaultConfig();
                    self.refreshAccounts();
                    L.hideModal();
                    self.showNotification('账号配置已清空, 请保存后生效', 'success');
                } }, '重置'),
                E('div', { 'style': 'text-align: right; font-size: 14px; color: #969696;' }, '真的不可逆喔...')
            ])
        ]);
    },

    scrollLogToBottom: function(logArea) {
        if (logArea) {
            logArea.scrollTop = logArea.scrollHeight;
        }
    },

    loadLog: function() {
        var self = this;
        var logArea = document.getElementById('campus-auth-log-content');
        if (!logArea)
            return;
        return execAction('campus-auth-log').then(function(result) {
            logArea.value = result || '暂无日志, 或客户端未启动';
            if (self.log_autoscroll)
                self.scrollLogToBottom(logArea);
        }).catch(function(error) {
            logArea.value = '日志读取失败: ' + (error && error.message ? error.message : error);
        });
    },

    downloadLog: function(logArea) {
        if (!logArea)
            return;
        var blob = new Blob([logArea.value || ''], { type: 'text/plain;charset=utf-8' });
        var url = URL.createObjectURL(blob);
        var anchor = document.createElement('a');
        anchor.href = url;
        anchor.download = 'campus-auth-run.log';
        document.body.appendChild(anchor);
        anchor.click();
        document.body.removeChild(anchor);
        URL.revokeObjectURL(url);
    },

    startLogAutoRefresh: function() {
        var self = this;
        if (self.logTimer)
            clearInterval(self.logTimer);
        self.logTimer = setInterval(function() {
            if (self.currentTab === 'tab3')
                self.loadLog();
        }, 5000);
    },

    stopLogAutoRefresh: function() {
        var self = this;
        if (self.logTimer) {
            clearInterval(self.logTimer);
            self.logTimer = null;
        }
    },

    switchTab: function(tabName) {
        var self = this;

        self.stopLogAutoRefresh();
        ['tab1', 'tab2', 'tab3'].forEach(function(name, index) {
            var item = self.tabItems[index];
            item.className = name === tabName ? 'cbi-tab' : 'cbi-tab-disabled';
        });
        self.basic_panel.style.display = tabName === 'tab1' ? 'block' : 'none';
        self.accounts_panel.style.display = tabName === 'tab2' ? 'block' : 'none';
        self.log_panel.style.display = tabName === 'tab3' ? 'block' : 'none';
        self.currentTab = tabName;
        if (tabName === 'tab3') {
            self.showNotification('正在读取日志', 'info');
            self.loadLog();
            self.startLogAutoRefresh();
        }
    }
});
