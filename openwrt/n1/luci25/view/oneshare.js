'use strict';
'require view';
'require dom';

// OneNetShare 管理页（OpenWrt 25.12 / iStoreOS 25.x：JS + ucode 版 LuCI）。
// 侧边栏「服务 → OneNetShare」进入；页面内嵌 proxy 自带的管理界面（:18090）。
return view.extend({
	load: function() {
		return null;
	},

	render: function() {
		var base = window.location.protocol + '//' + window.location.hostname + ':18090/';
		var iframe = E('iframe', {
			'src': base,
			'style': 'width:100%;height:calc(100vh - 170px);min-height:520px;border:0;border-radius:6px;background:#fff'
		});
		return E('div', { 'class': 'cbi-section' }, [
			E('h2', {}, 'OneNetShare'),
			E('p', { 'class': 'cbi-section-descr' }, [
				'透明代理 + 防检测管理页。若下方未加载，请直接打开 ',
				E('a', { 'href': base, 'target': '_blank' }, base)
			]),
			iframe
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
