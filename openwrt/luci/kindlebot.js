'use strict';
'require view';
'require rpc';
'require ui';

function method(name, params) {
	return rpc.declare({ object: 'kindlebot', method: name, params: params || [], reject: true });
}

const getConfig = method('get');
const getStatus = method('status');
const saveConfig = method('save', ['settings', 'revision']);
const control = method('control', ['action']);

function checked(result) {
	if (!result || result.error)
		throw new Error(result && result.error || 'Служба rpcd не ответила');
	return result;
}

function notify(message, type) {
	ui.addNotification(null, E('p', {}, [document.createTextNode(message)]), type);
}

function button(label, fn, style) {
	return E('button', { 'type': 'button', 'class': 'btn cbi-button ' + (style || ''),
		'click': function(ev) {
			ev.preventDefault();
			const btn = ev.currentTarget;
			btn.disabled = true;
			Promise.resolve().then(fn).catch(function(e) {
				notify(e.message, 'error');
			}).finally(function() { btn.disabled = false; });
		}
	}, label);
}

function section(title) {
	return E('div', { 'class': 'cbi-section' }, [ E('h3', {}, title) ]);
}

function field(parent, label, input, hint) {
	const wrap = E('label', { 'class': 'cbi-value kdb-field' }, [
		E('span', { 'class': 'cbi-value-title' }, label),
		E('span', { 'class': 'cbi-value-field' }, [input])
	]);
	if (hint)
		wrap.lastChild.appendChild(E('span', { 'class': 'cbi-value-description' }, hint));
	parent.appendChild(wrap);
	return input;
}

function text(parent, label, val, hint, type) {
	const input = E('input', { 'class': 'cbi-input-text', 'type': type || 'text',
		'autocomplete': type === 'password' ? 'new-password' : 'off' });
	input.value = val == null ? '' : val;
	return field(parent, label, input, hint);
}

function integer(parent, label, val, min, max) {
	const input = text(parent, label, val, min + ' – ' + max, 'number');
	input.min = min;
	input.max = max;
	input.required = true;
	return input;
}

function select(parent, label, val, options) {
	const el = E('select', { 'class': 'cbi-input-select' },
		options.map(function(o) { return E('option', { 'value': o[0] }, o[1]); }));
	el.value = val;
	return field(parent, label, el);
}

function toggle(parent, label, enabled, group, hint) {
	const check = field(parent, label, E('input', { 'type': 'checkbox' }), hint);
	check.checked = enabled;
	function show() { group.hidden = !check.checked; group.disabled = !check.checked; }
	check.addEventListener('change', show);
	show();
	parent.appendChild(group);
	return check;
}

function list(input) {
	return input.value.trim().split(/[,;\s]+/).filter(Boolean);
}

function keyed(items, label) {
	const out = Object.create(null);
	items.forEach(function(item) {
		const key = item.key.value.trim();
		if (!/^[a-zA-Z0-9_-]{1,20}$/.test(key) || key in out)
			throw new Error(label + ' — нужен уникальный ID до 20 символов из букв A–Z, цифр, _ и -');
		out[key] = item.read();
	});
	return out;
}

function editor(container, items, title, fill) {
	const block = E('div', { 'class': 'kdb-editor' });
	const header = E('div', { 'class': 'kdb-bar' }, [E('strong', {}, title)]);
	block.appendChild(header);
	const item = fill(block);
	items.push(item);
	header.appendChild(button('Удалить', function() {
		items.splice(items.indexOf(item), 1);
		block.remove();
	}, 'cbi-button-remove'));
	container.appendChild(block);
}

function deviceForm(container, devices, id, d) {
	editor(container, devices, 'Устройство Kindle', function(block) {
		const key = text(block, 'ID устройства', id, 'Сохраняйте ID неизменным для избранного и очереди.');
		const label = text(block, 'Название в боте', d.label);
		const host = text(block, 'IP или имя хоста', d.host);
		const port = integer(block, 'Порт SSH', d.port || 2222, 1, 65535);
		const user = text(block, 'Пользователь SSH', d.user || 'root');
		const identity = text(block, 'Путь к приватному ключу', d.key || '/etc/kindlebot/keys/' + id);
		const known = text(block, 'Файл known_hosts', d.known_hosts || '/etc/kindlebot/keys/known_hosts',
			'Создайте ключ и подтвердите отпечаток Kindle по SSH до сохранения.');
		const folders = [], area = E('div');
		function addFolder(fid, folder) {
			editor(area, folders, 'Папка', function(row) {
				const fkey = text(row, 'ID папки', fid);
				const path = text(row, 'Путь на ридере', folder.path, 'Например, /mnt/us/documents/Books');
				const reader = select(row, 'Читалка', folder.reader, [['stock', 'Kindle'], ['ko', 'KOReader']]);
				return { key: fkey, read: function() { return { path: path.value.trim(), reader: reader.value }; } };
			});
		}
		Object.keys(d.folders || {}).forEach(function(k) { addFolder(k, d.folders[k]); });
		block.appendChild(area);
		block.appendChild(button('Добавить папку', function() { addFolder('', {path: '/mnt/us/Books', reader: 'ko'}); }, 'cbi-button-add'));
		return { key: key, read: function() {
			if (!folders.length) throw new Error('Добавьте хотя бы одну папку для каждого Kindle.');
			return { label: label.value.trim(), host: host.value.trim(), port: Number(port.value),
				user: user.value.trim(), key: identity.value.trim(), known_hosts: known.value.trim(),
				folders: keyed(folders, 'Папка') };
		} };
	});
}

return view.extend({
	load: function() { return Promise.all([getConfig(), getStatus()]); },
	render: function(data) {
		let state = checked(data[0]);
		const cfg = JSON.parse(state.settings), smtp = cfg.smtp || {};
		const writable = typeof L.hasViewPermission !== 'function' || !!L.hasViewPermission();
		const root = E('div', { 'class': 'kdb-view' }, [
			E('style', {}, '.kdb-view [hidden]{display:none!important}.kdb-view fieldset{margin:0;padding:0;border:0;min-width:0}.kdb-view .kdb-bar{display:flex;flex-wrap:wrap;align-items:center;gap:.55rem;margin:.75rem 0}.kdb-view .kdb-editor{padding:0 1rem 1rem;border-inline-start:3px solid #71869b;margin:.9rem 0}.kdb-view .kdb-field{display:block}.kdb-view .cbi-value-description{display:block;margin-top:.3rem}.kdb-view .kdb-field input:not([type=checkbox]){width:26rem;max-width:100%}.kdb-view .kdb-health{white-space:pre-line;line-height:1.6}.kdb-view .kdb-editor strong{margin-inline-end:auto}'),
			E('h2', {}, 'KindleDeliveryBot')
		]);
		const service = section('Служба');
		const health = E('div', { 'class': 'kdb-health', 'role': 'status' });
		const controls = E('div', { 'class': 'kdb-bar' });
		function display(s) {
			checked(s);
			health.textContent = (s.running ? '● Запущена' : '○ Остановлена') +
				'   ·   Автозапуск ' + (s.enabled ? 'включён' : 'выключен') +
				'\n' + s.system + (s.free == null ? '' : '\nСвободно на диске — ' + s.free + ' МиБ');
			controls.replaceChildren();
			if (writable) {
				function action(title, name) {
					controls.appendChild(button(title, function() {
						return control(name).then(checked).then(function() {
							return new Promise(function(done) { window.setTimeout(done, 900); });
						}).then(refresh);
					}, 'cbi-button-action'));
				}
				if (s.running) { action('Перезапустить', 'restart'); action('Остановить', 'stop'); }
				else action('Запустить', 'start');
				action(s.enabled ? 'Выключить автозапуск' : 'Включить автозапуск', s.enabled ? 'disable' : 'enable');
			}
			controls.appendChild(button('Обновить статус', refresh));
		}
		function refresh() { return getStatus().then(display); }
		display(data[1]);
		service.appendChild(health);
		service.appendChild(controls);
		root.appendChild(service);

		const tabs = E('div', { 'class': 'kdb-bar' });
		const form = E('fieldset');
		form.disabled = !writable;
		const panels = [];
		function activate(index) {
			panels.forEach(function(p, i) {
				p.el.hidden = i !== index;
				p.btn.classList.toggle('cbi-button-positive', i === index);
				p.btn.setAttribute('aria-pressed', String(i === index));
			});
		}
		function panel(title) {
			const index = panels.length, el = section(title);
			const btn = button(title, function() { activate(index); });
			panels.push({ el: el, btn: btn });
			tabs.appendChild(btn); form.appendChild(el);
			return el;
		}
		const base = panel('Telegram'), wifi = panel('Kindle по Wi-Fi'), cloud = panel('Amazon'), resources = panel('Ресурсы');
		const token = text(base, 'Токен BotFather', '', 'Для замены введите новый токен.', 'password');
		const users = text(base, 'Telegram ID', (cfg.allowed_users || []).filter(Boolean).join(', '), 'Числовые ID доверенных пользователей через запятую.');
		const local = text(base, 'Каталог локального API', cfg.local_api_dir, 'Для обычного Telegram оставьте пустым. Для локального API нужен сервер на 127.0.0.1:8081.');
		const devices = [], deviceList = E('div');
		wifi.appendChild(E('p', {}, 'Для отправки только через Amazon удалите устройства из списка.'));
		wifi.appendChild(deviceList);
		Object.keys(cfg.devices || {}).forEach(function(k) { deviceForm(deviceList, devices, k, cfg.devices[k]); });
		wifi.appendChild(button('Добавить Kindle', function() {
			deviceForm(deviceList, devices, '', { folders: { books: { path: '/mnt/us/documents/Books', reader: 'stock' } } });
		}, 'cbi-button-add'));

		const mail = E('fieldset');
		const useMail = toggle(cloud, 'Отправлять через SMTP', !!cfg.smtp && smtp.host !== 'smtp.example.org', mail,
			'Сохранение с отключённой почтой удалит настройки SMTP. Добавьте отправителя в разрешённые адреса Amazon.');
		const host = text(mail, 'SMTP-сервер', smtp.host);
		const port = integer(mail, 'Порт', smtp.port || 465, 1, 65535);
		const security = select(mail, 'Защита', smtp.security || 'ssl', [['ssl', 'TLS'], ['starttls', 'STARTTLS']]);
		const user = text(mail, 'Логин', smtp.user);
		const password = text(mail, 'Пароль приложения', '', 'При изменении сервера или логина введите пароль повторно.', 'password');
		const sender = text(mail, 'Отправитель', smtp.sender);
		const accounts = text(mail, 'Адреса Kindle', (smtp.accounts || []).join(', '), 'Адреса @kindle.com через запятую. Можно вводить и в боте.');
		const attachment = integer(mail, 'Вложение, МиБ', smtp.max_attachment_mb || 17, 1, 4096);
		function placeholders() {
			token.placeholder = state.has_token ? 'Сохранён · оставить без изменений' : 'Введите токен';
			password.placeholder = state.has_password ? 'Сохранён · оставить без изменений' : 'Введите пароль';
		}
		placeholders();
		const dir = text(resources, 'Каталог данных', cfg.data_dir, 'Создайте папку на постоянном накопителе. При смене пути очередь автоматически не переносится.');
		const maxFile = integer(resources, 'Файл, МиБ', cfg.max_local_mb, 1, 4096);
		const maxQueue = integer(resources, 'Очередь, МиБ', cfg.max_queue_mb, 1, 1048576);
		const workers = integer(resources, 'Обработчики', cfg.workers, 1, 4);
		const nice = integer(resources, 'Приоритет nice', cfg.nice, 0, 19);
		const timeout = integer(resources, 'Конвертация, секунд', cfg.conversion_timeout_sec, 10, 86400);
		const image = text(resources, 'Docker-образ Calibre', cfg.converter_image, 'Пустое поле отключает резервный Calibre.');
		const memory = text(resources, 'Память Calibre', cfg.converter_memory, 'Например, 768m');
		activate(0);
		root.appendChild(tabs); root.appendChild(form);
		function save(apply) {
			for (let i = 0; i < panels.length; i++) {
				const bad = panels[i].el.querySelector('input:invalid');
				if (bad) { activate(i); bad.reportValidity(); return; }
			}
			const ids = list(users);
			if (!ids.length || ids.some(function(id) { return !/^[1-9]\d*$/.test(id) || !Number.isSafeInteger(Number(id)); })) {
				activate(0); throw new Error('Укажите числовые Telegram ID через запятую.');
			}
			const conf = {
				telegram_token: token.value.trim(), allowed_users: ids.map(Number), local_api_dir: local.value.trim() || null,
				data_dir: dir.value.trim(), max_local_mb: Number(maxFile.value), max_queue_mb: Number(maxQueue.value),
				workers: Number(workers.value), nice: Number(nice.value), conversion_timeout_sec: Number(timeout.value),
				converter_image: image.value.trim() || null, converter_memory: memory.value.trim(),
				devices: keyed(devices, 'Устройство'), smtp: useMail.checked ? {
					host: host.value.trim(), port: Number(port.value), security: security.value,
					user: user.value.trim(), password: password.value, sender: sender.value.trim(),
					accounts: list(accounts), max_attachment_mb: Number(attachment.value)
				} : null
			};
			if (!conf.smtp && !devices.length) throw new Error('Добавьте Kindle или включите SMTP.');
			form.disabled = true;
			return saveConfig(JSON.stringify(conf), state.revision).then(checked).then(function(reply) {
				state = reply;
				token.value = ''; password.value = ''; placeholders();
				if (!apply) { notify('Настройки сохранены. Для применения перезапустите службу.', 'info'); return; }
				return control('restart').then(checked).then(function() {
					notify('Настройки сохранены. Запрошен перезапуск службы.', 'info');
					return new Promise(function(done) { window.setTimeout(done, 1000); });
				}).then(refresh);
			}).finally(function() { form.disabled = false; });
		}
		if (writable) root.appendChild(E('div', { 'class': 'cbi-page-actions kdb-bar' }, [
			button('Сохранить и перезапустить', function() { return save(true); }, 'cbi-button-apply'),
			button('Сохранить', function() { return save(false); }, 'cbi-button-save'),
			button('Сбросить изменения', function() { window.location.reload(); })
		]));
		return root;
	},
	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
