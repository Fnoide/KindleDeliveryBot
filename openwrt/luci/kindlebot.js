'use strict';
'require view';
'require rpc';
'require ui';
'require request';

function method(name, params) {
	return rpc.declare({ object: 'kindlebot', method: name, params: params || [], reject: true });
}

const getConfig = method('get');
const getStatus = method('status');
const saveConfig = method('save', ['settings', 'revision']);
const control = method('control', ['action']);
const setup = method('setup', ['action', 'settings']);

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

function choice(parent, label, options) {
	const input = E('select', { 'class': 'cbi-input-select' });
	options.forEach(function(pair) {
		const item = E('option', { 'value': pair[0] });
		item.textContent = pair[1];
		input.appendChild(item);
	});
	return field(parent, label, input);
}

function call(action, payload) {
	return setup(action, JSON.stringify(payload || {})).then(checked);
}

function upload(file, path, bar) {
	const data = new FormData();
	data.append('sessionid', L.env.sessionid);
	data.append('filename', path);
	data.append('filedata', file);
	return request.post(L.env.cgi_base + '/cgi-upload', data, {
		timeout: 0,
		progress: function(ev) {
			if (ev.lengthComputable) bar.value = ev.loaded / ev.total;
		}
	}).then(function(res) {
		const reply = res.json();
		if (!res.ok || !reply || reply.failure || (reply.size != null && Number(reply.size) !== file.size))
			throw new Error('Загрузка прервана. Проверьте права администратора LuCI и свободное место.');
	});
}

return view.extend({
	load: function() { return Promise.all([getConfig(), getStatus()]); },
	render: function(data) {
		let state = checked(data[0]), current = checked(data[1]);
		const cfg = JSON.parse(state.settings);
		const writable = typeof L.hasViewPermission !== 'function' || !!L.hasViewPermission();
		const root = E('div', { 'class': 'kdb' }, [
			E('style', {}, '.kdb{max-width:62rem;margin:auto}.kdb [hidden]{display:none!important}.kdb .bar{display:flex;align-items:center;gap:.65rem;flex-wrap:wrap;margin:.8rem 0}.kdb .status{margin-right:auto}.kdb .cbi-section{padding:1.2rem;margin:.9rem 0;border:1px solid #8799ac55;border-radius:.65rem}.kdb .kdb-field{display:block;margin:.7rem 0}.kdb input:not([type=checkbox]),.kdb select{width:26rem;max-width:100%;box-sizing:border-box}.kdb .cbi-value-description{display:block;margin-top:.25rem}.kdb .kdb-confirm{border:1px solid #8799ac88;padding:.8rem;border-radius:.5rem}.kdb .kdb-confirm .hint{margin-top:0}.kdb .kdb-problem{border-left:3px solid #d98420;padding-left:.6rem}.kdb #kindlebot-telegram button{min-height:44px;white-space:normal;height:auto;touch-action:manipulation}.kdb summary{cursor:pointer;font-weight:600}.kdb .device{display:flex;align-items:center;gap:.65rem;margin:.6rem 0;flex-wrap:wrap}.kdb .device label{overflow-wrap:anywhere;flex:1;min-width:8rem}.kdb .device input[type=text]{width:17rem}.kdb .hint{line-height:1.55;white-space:pre-line;overflow-wrap:anywhere}.kdb progress{width:100%}.kdb h3{margin:0 0 .6rem}.kdb .account{padding:.75rem 0;border-top:1px solid #8799ac55}.kdb fieldset{margin:0;padding:0;border:0;min-width:0}'),
			E('h2', {}, 'KindleDeliveryBot')
		]);
		function bar() { return E('div', { 'class': 'bar' }, Array.from(arguments)); }
		function note(msg) { return E('p', { 'class': 'hint', 'role': 'status' }, msg || ''); }
		const secure = window.location.protocol === 'https:';
		let httpsURL = '';
		if (!secure) {
			const port = Number(current.https_port) || 443;
			const address = new URL(window.location.href);
			address.protocol = 'https:';
			address.port = port === 443 ? '' : String(port);
			address.search = address.hash = address.username = address.password = '';
			httpsURL = address.href;
			const hint = section('Защищённое подключение');
			hint.append(note('Откройте эту страницу по HTTPS перед вводом токена Telegram и привязкой Amazon. Может потребоваться повторный вход в LuCI.'),
				E('a', { 'class':'btn cbi-button cbi-button-positive', 'href':address.href, 'referrerpolicy':'no-referrer' }, 'Открыть LuCI по HTTPS'));
			root.appendChild(hint);
		}
		const health = E('strong', { 'class': 'status' });
		const commands = bar();
		const uploadPage = E('fieldset'), configPage = E('fieldset');
		configPage.disabled = !writable;
		const sendTab = button('Отправить книгу', function() { tab(false); });
		const configTab = button('Настройка', function() { tab(true); });
		function tab(settings) {
			uploadPage.hidden = settings; configPage.hidden = !settings;
			sendTab.classList.toggle('cbi-button-positive', !settings);
			configTab.classList.toggle('cbi-button-positive', settings);
		}
		root.append(bar(health, button('Обновить статус', refresh)), bar(sendTab, configTab), uploadPage, configPage);
		const form = E('fieldset'), send = section('Отправить через Amazon');
		form.appendChild(send);
		const blocked = note('Завершите настройку и запустите службу, чтобы отправлять книги.');
		const saved = cfg.targets || {};
		const file = field(send, 'Книга или том', E('input', { 'type': 'file' }),
			'До ' + cfg.max_local_mb + ' МиБ на входе. Готовая книга для Amazon — до 200 МБ.');
		const kind = choice(send, 'Тип издания', [['','Выберите тип'],['book','Книга'],['manga','Манга'],['comic','Комикс']]);
		const spreadRow = E('div'), directionRow = E('div');
		const spread = choice(spreadRow, 'Горизонтальные страницы', []);
		const direction = choice(directionRow, 'Направление чтения', []);
		spreadRow.hidden = directionRow.hidden = true;
		send.append(spreadRow, directionRow);
		const format = choice(send, 'Формат', []);
		const info = note('Выберите файл, затем укажите тип издания.');
		send.appendChild(info);
		const coverRow = E('div');
		const cover = field(coverRow, 'Своя обложка', E('input', {type:'file', accept:'image/jpeg,image/png,image/webp'}),
			'JPEG, PNG или WebP до 8 МиБ и 12 Мп.');
		const coverInfo = note();
		const preview = E('img', {referrerpolicy:'no-referrer', alt:'Обложка', style:'max-height:9rem;max-width:7rem;object-fit:contain'});
		let coverModes = [], previewURL = '', chosenCover = 0, staged = null;
		function clearCover() {
			chosenCover = 0;
			preview.title = '';
			cover.value = '';
			if (previewURL) URL.revokeObjectURL(previewURL);
			previewURL = '';
			preview.hidden = removeCover.hidden = true;
		}
		const removeCover = button('Убрать обложку', clearCover);
		coverRow.append(coverInfo, bar(preview, removeCover));
		coverRow.hidden = true;
		clearCover();
		send.appendChild(coverRow);
		cover.addEventListener('change', function() {
			chosenCover = 0;
			if (previewURL) URL.revokeObjectURL(previewURL);
			previewURL = '';
			const img = cover.files[0];
			if (!img) return clearCover();
			if (!img.size || img.size > 8*1024*1024) {
				clearCover();
				notify('Выберите непустое изображение до 8 МиБ.', 'error');
				return;
			}
			removeCover.hidden = false;
			if (['image/jpeg','image/webp','image/png'].includes(img.type)) {
				preview.src = previewURL = URL.createObjectURL(img);
				preview.hidden = false;
			} else preview.hidden = true;
		});
		const search = E('details', {}, [E('summary', {}, 'Найти обложку')]);
		const catalogNames = {ol:'Open Library', apple:'Apple Books', wiki:'Wikidata', google:'Google Books', hardcover:'Hardcover'};
		const sources = Array.isArray(state.cover_sources) ? state.cover_sources : ['ol'];
		const source = choice(search, 'Где искать', [['all','Все каталоги']].concat(sources.map(s=>[s,catalogNames[s]])));
		source.value = 'all';
		const title = text(search, 'Название или ISBN', '');
		const author = text(search, 'Автор', '');
		title.maxLength = 150;
		author.maxLength = 100;
		const searchInfo = note(), gallery = bar();
		function discardStage() {
			if (staged) call('discard', {id:staged.id}).catch(function() {});
			staged = null;
		}
		function resetSearch() {
			search.open = false;
			title.value = author.value = searchInfo.textContent = '';
			gallery.replaceChildren();
		}
		function showResults(hits, unavailable) {
			gallery.replaceChildren();
			const missing = (unavailable || []).join(', ');
			searchInfo.textContent = (hits.length ? 'Нажмите на обложку, чтобы выбрать её.' :
				(missing ? 'Нет результатов. Повторите поиск позже или загрузите свою обложку.' :
				'Обложек не нашлось. Попробуйте другое название или уберите автора.')) +
				(missing ? '\nНедоступны · ' + missing : '');
			hits.forEach(function(hit, index) {
				const provider = catalogNames[hit.ref ? hit.ref.split(':')[0] : 'ol'];
				const thumb = hit.thumb || ('https://covers.openlibrary.org/b/id/' + hit.id + '-M.jpg?default=false');
				const btn = button('Выбрать №' + (index + 1), function() {
					clearCover();
					chosenCover = hit.ref || hit.id;
					preview.src = thumb;
					preview.title = btn.title;
					preview.hidden = removeCover.hidden = false;
					search.open = false;
				});
				btn.title = [provider,hit.title,hit.author].filter(Boolean).join(' · ');
				btn.append(E('img', {src:thumb, alt:hit.title || '№' + (index+1), loading:'lazy',
					referrerpolicy:'no-referrer', style:'display:block;width:6rem;height:9rem;object-fit:contain;margin:.3rem auto'}),
					E('small', {style:'display:block'}, provider));
				btn.style.height = 'auto';
				gallery.appendChild(btn);
			});
		}
		async function inspectBook() {
			const f = file.files[0];
			if (!f || !target.value || !format.value) throw new Error('Выберите файл, формат и Kindle.');
			if (!/\.(?:fb2(?:\.zip)?|fbz|epub)$/i.test(f.name)) {
				title.value = f.name.replace(/\.[^.]+$/, '').replace(/_/g, ' ').slice(0,150);
				author.value = '';
				gallery.replaceChildren();
				searchInfo.textContent = 'Для этого формата взято имя файла. Проверьте название перед поиском.';
				return;
			}
			const params = { choice:{target:target.value,mode:format.value}, name:f.name, size:f.size };
			form.disabled = true;
			try {
				searchInfo.textContent = 'Читаем данные книги на NanoPi…';
				if (!staged) {
					staged = await call('stage', params);
					progress.hidden = false;
					progress.value = 0;
					await upload(f, staged.path, progress);
				}
				params.id = staged.id;
				const q = (await call('book-info', params)).query;
				title.value = q.title || q.isbn || '';
				author.value = q.author || '';
				gallery.replaceChildren();
				searchInfo.textContent = title.value ? 'Проверьте данные и нажмите «Найти обложки».' : 'Введите название книги или ISBN.';
			} catch(e) {
				discardStage();
				searchInfo.textContent = e.message;
			} finally {
				form.disabled = false;
				progress.hidden = true;
			}
		}
		async function findCovers() {
			const q = {title:title.value.trim(),author:author.value.trim()};
			if (!q.title) throw new Error('Укажите название или ISBN.');
			const isbn = q.title.replace(/[- ]/g,'').toUpperCase();
			if (/^(?:\d{9}[\dX]|97[89]\d{10})$/.test(isbn)) {
				q.isbn = isbn;
				q.title = q.author = '';
			}
			gallery.replaceChildren();
			searchInfo.textContent = 'Ищем обложки…';
			form.disabled = true;
			try {
				const res = (await call('cover-search', {query:q,source:source.value})).results;
				const hits = res.hits || [];
				if (res.work && hits.length < 18) {
					try {
						const more = (await call('cover-editions', {work:res.work})).results;
						(more.hits || []).forEach(function(h) {
							if (!hits.some(x=>x.id === h.id)) hits.push({id:h.id,title:res.title,author:res.author});
						});
					} catch(e) { if (!hits.length) throw e; }
				}
				showResults(hits.slice(0,18),res.unavailable);
			} catch(e) {
				searchInfo.textContent = e.message;
			} finally { form.disabled = false; }
		}
		source.addEventListener('change',function(){gallery.replaceChildren(); searchInfo.textContent = '';});
		search.append(note('После нажатия «Найти обложки» каталоги получают название и автора либо ISBN. Wikidata ищет только по названию. На NanoPi можно прочитать данные FB2, FBZ, FB2.ZIP или EPUB. В других форматах используется имя файла.'),
			bar(button('Заполнить из файла', inspectBook), button('Найти обложки', findCovers)), searchInfo, gallery);
		coverRow.appendChild(search);
		function showCover() {
			coverRow.hidden = format.disabled || !coverModes.includes(format.value);
			if (coverRow.hidden) return clearCover();
			const front = format.value === 'epub' || (format.value === 'cover' && /\.epub$/i.test(file.files[0].name));
			coverInfo.textContent = (format.value === 'cover' ? 'Выберите изображение. ' : 'Необязательно. ') +
				(front ? 'В EPUB обложка заменит исходную или добавится, если её нет.' : 'Обложка будет перед первой страницей. Все исходные страницы сохранятся.');
		}
		format.addEventListener('change', showCover);
		const target = choice(send, 'Получатель', Object.keys(saved).map(function(id) { return [id, saved[id].label]; }));
		let generation = 0;
		kind.disabled = format.disabled = target.disabled = true;
		function options(row, select, items, placeholder) {
			const currentValue = select.value;
			row.hidden = !items || !items.length;
			select.replaceChildren(E('option', {value:''}, placeholder));
			(items || []).forEach(function(o) {
				select.appendChild(E('option', {value:o.callback_data}, o.text));
			});
			select.value = (items || []).some(function(o) { return currentValue === o.callback_data; }) ? currentValue : '';
		}
		async function updateFormats() {
			const currentRequest = ++generation, f = file.files[0];
			format.replaceChildren();
			coverRow.hidden = true;
			coverModes = [];
			format.disabled = target.disabled = true;
			kind.disabled = !f;
			if (!kind.value) spreadRow.hidden = directionRow.hidden = true;
			if (!spread.value) directionRow.hidden = true;
			info.textContent = f ? 'Выберите тип издания.' : 'Сначала выберите файл.';
			if (!f || !kind.value) return;
			info.textContent = 'Подбираем форматы…';
			try {
				const result = await call('formats', {name:f.name, size:f.size, kind:kind.value, spread:spread.value || '', direction:direction.value || ''});
				if (currentRequest !== generation) return;
				options(spreadRow, spread, result.spreads, 'Выберите способ');
				options(directionRow, direction, result.directions, 'Выберите направление');
				(result.formats || []).forEach(function(o) {
					format.appendChild(E('option', {value:o.callback_data}, o.text));
				});
				format.disabled = target.disabled = !format.children.length;
				coverModes = result.covers || [];
				showCover();
				info.textContent = result.hint;
			} catch(e) { if (currentRequest === generation) info.textContent = e.message; }
		}
		function resetLayout() {
			clearCover();
			spread.value = direction.value = '';
			spreadRow.hidden = directionRow.hidden = true;
			return updateFormats();
		}
		file.addEventListener('change', function() { discardStage(); resetSearch(); kind.value = ''; feedback.textContent = ''; return resetLayout(); });
		kind.addEventListener('change', resetLayout);
		spread.addEventListener('change', function() { direction.value = ''; directionRow.hidden = true; return updateFormats(); });
		direction.addEventListener('change', updateFormats);
		const progress = E('progress', { 'max': '1' });
		progress.hidden = true;
		const feedback = note();
		async function sendFile() {
			const f = file.files[0];
			if (!f || !target.value || format.disabled || !format.value) throw new Error('Выберите файл, тип издания, формат и Kindle.');
			const params = { choice: { target: target.value, mode: format.value }, size: f.size, name: f.name };
			const img = coverRow.hidden || chosenCover ? null : cover.files[0];
			if (!coverRow.hidden && chosenCover) {
				if (typeof chosenCover === 'string') params.cover_ref = chosenCover;
				else params.cover_id = chosenCover;
			}
			if (format.value === 'cover' && !img && !params.cover_id && !params.cover_ref) throw new Error('Сначала выберите обложку.');
			if (img) params.cover_size = img.size;
			form.disabled = true;
			try {
				const task = staged || await call('prepare', params);
				params.id = task.id;
				progress.hidden = false; progress.value = 0;
				if (img) {
					if (!task.cover_path) throw new Error('Обновите KindleDeliveryBot и страницу LuCI.');
					feedback.textContent = 'Загрузка обложки…';
					await upload(img, task.cover_path, progress);
					progress.value = 0;
				}
				if (!staged) {
					feedback.textContent = 'Загрузка на NanoPi…';
					await upload(f, task.path, progress);
				}
				feedback.textContent = 'Добавление в очередь…';
				const result = await call('upload', params);
				feedback.textContent = 'Задание №' + result.job + ' в очереди. Результат придёт первому пользователю Telegram из настроек. История доступна по /queue.';
				staged = null;
				resetSearch();
				file.value = '';
				kind.value = '';
				resetLayout();
			} catch (e) {
				staged = null;
				if (!params.id) throw e;
				call('discard', params).catch(function() {});
				feedback.textContent = 'Не удалось подтвердить добавление. Перед повтором проверьте /queue.';
				throw e;
			} finally {
				progress.hidden = true;
				form.disabled = false;
				kind.disabled = target.disabled = format.disabled = !kind.value;
			}
		}
		send.append(note('Книга попадёт в облачную библиотеку Amazon.'),
			bar(button('Отправить', sendFile, 'cbi-button-apply')), progress, feedback);
		uploadPage.append(blocked, form);
		const telegram = section('1. Telegram');
		const token = text(telegram, 'Токен от BotFather', '', 'Сохранённый токен можно оставить без изменений.', 'password');
		token.disabled = !secure;
		token.placeholder = state.has_token ? 'Токен сохранён' : 'Вставьте токен';
		const users = text(telegram, 'Ваш Telegram ID', (cfg.allowed_users || []).filter(Boolean).join(', '),
			'Первый ID принадлежит владельцу. Для ручного доступа укажите остальные ID через запятую. В режиме группы доступ определяется членством.');
		const localPanel = E('details', {}, [E('summary', {}, 'Большие файлы в Telegram · локальный Bot API')]);
		const apiStatus = note('Сначала сохраните основные настройки Telegram и Amazon.');
		const app = E('fieldset');
		const apiID = text(app, 'api_id', '', 'Числовой идентификатор приложения Telegram.');
		const apiHash = text(app, 'api_hash', '', 'Ключ приложения из 32 символов. Сохранённое значение скрыто.', 'password');
		const launch = button('Установить и подключить', function() { return switchAPI('local-install'); }, 'cbi-button-positive');
		const back = button('Вернуться в облако', function() { return switchAPI('local-cloud'); });
		let watching = false, timer;
		async function checkAPI() {
			window.clearTimeout(timer);
			const s = await call('local-status');
			apiStatus.textContent = (s.manual ? 'Подключён внешний локальный API.' :
				s.managed ? 'Локальный API · ' + (s.running ? 'сервер работает' : 'сервер остановлен') :
				'Облачный API · загрузка до 20 МБ') + (s.message ? '\n' + s.message : '');
			app.disabled = !secure || s.busy || s.manual || !state.has_token || !Object.keys(saved).length;
			launch.textContent = s.managed ? 'Повторить подключение' : 'Установить и подключить';
			back.hidden = !s.managed;
			apiID.placeholder = apiHash.placeholder = s.saved ? 'Сохранено · оставьте оба поля пустыми' : '';
			if (s.busy) {
				watching = true;
				timer = window.setTimeout(function() {
					if (root.isConnected) checkAPI().catch(function(e) { apiStatus.textContent = e.message; });
				}, 2500);
			} else if (watching) {
				watching = false;
				notify(s.message || 'Обновите страницу для проверки состояния.', 'info');
				window.setTimeout(function() { window.location.reload(); }, 3500);
			}
		}
		async function switchAPI(action) {
			if (window.location.protocol !== 'https:') throw new Error('Для настройки Telegram откройте LuCI по HTTPS.');
			const install = action === 'local-install';
			if (!window.confirm(install ?
				'Бот ненадолго остановится. После выхода из облачного API вернуться в него можно через 10 минут. Сохраните изменения перед переключением. Продолжить?' :
				'Бот отключит локальный сервер. Размер файла через Telegram снова будет ограничен 20 МБ. Кэш и ключи останутся на NanoPi. Продолжить?')) return;
			app.disabled = true;
			try {
				await call(action, { revision:state.revision, login:install ? { api_id:apiID.value.trim(), api_hash:apiHash.value.trim() } : {} });
				apiHash.value = apiID.value = '';
				watching = true;
				await checkAPI();
			} catch (e) { app.disabled = false; throw e; }
		}
		app.appendChild(bar(launch, back));
		app.disabled = true;
		localPanel.append(note('Для отправки манги документом из Telegram сохраните настройки и дождитесь завершения активных передач. Получите api_id и api_hash, создав приложение в Telegram. Не отправляйте их в чат.'),
			E('a', { 'href':'https://my.telegram.org/apps', 'target':'_blank', 'rel':'noopener noreferrer' }, 'Открыть my.telegram.org ↗'),
			apiStatus, app, button('Проверить состояние', checkAPI));
		localPanel.addEventListener('toggle', function() {
			if (localPanel.open) checkAPI().catch(function(e) { apiStatus.textContent = e.message; });
		});
		telegram.append(note('При ручном доступе используйте /zlib в Telegram. Для совместного поиска откройте раздел «Семейный доступ».'), localPanel);
		const amazon = section('2. Аккаунт Amazon');
		amazon.appendChild(note('Войдите на сайте Amazon. Бот зарегистрирует клиент Send to Kindle и сохранит ключ доступа на NanoPi. Интеграция неофициальная. Пароль вводите только на сайте Amazon.'));
		const accounts = E('div'), signIn = E('div');
		const selections = new Map(), accountBoxes = new Map();
		function showAccount(id) {
			const box = E('div', { 'class': 'account' });
			const heading = E('strong');
			heading.textContent = 'Amazon · ' + id.slice(-6);
			const list = E('div'), hint = note();
			const rows = new Map();
			function addDevice(key, device, selected) {
				const check = E('input', { 'type':'checkbox' });
				check.checked = selected;
				const label = E('label', {}, [check, document.createTextNode(' ' + device.label)]);
				const name = E('input', { 'type':'text', 'class':'cbi-input-text', 'maxlength':'60', 'aria-label':'Название Kindle в боте' });
				name.value = device.label;
				const item = { check: check, device: device, name: name };
				selections.set(key, item); rows.set(key, item);
				list.appendChild(E('div', { 'class':'device' }, [label, name]));
			}
			Object.keys(saved).forEach(function(key) {
				if (saved[key].account === id) addDevice(key, saved[key], true);
			});
			async function devices() {
				hint.textContent = 'Запрашиваем список у Amazon…';
				try {
					const reply = await call('devices', { id: id });
					const keys = Object.keys(reply.targets || {});
					const previous = new Map(rows);
					rows.forEach(function(_, k) { selections.delete(k); });
					rows.clear(); list.replaceChildren();
					keys.forEach(function(key) {
						const old = previous.get(key);
						const device = reply.targets[key];
						if (old) device.label = old.name.value;
						addDevice(key, device, old ? old.check.checked : keys.length === 1 && !previous.size);
					});
					hint.textContent = keys.length ? 'Отметьте нужные устройства. Справа можно изменить название в боте.' : 'Amazon не вернул устройства. Проверьте регистрацию Kindle в этом аккаунте.';
				} catch (e) { hint.textContent = e.message; }
			}
			const forget = button('Отключить', async function() {
				if (!window.confirm('Удалить ключ этого аккаунта с NanoPi? Для отзыва доступа в Amazon удалите регистрацию клиента на сайте Amazon.')) return;
				await call('forget', { id: id });
				rows.forEach(function(_, k) { selections.delete(k); });
				box.remove(); accountBoxes.delete(id);
				notify('Привязка удалена. Сохраните изменения и перезапустите службу.', 'info');
			});
			if (!rows.size) hint.textContent = 'Нажмите «Показать устройства» и выберите Kindle.';
			box.append(bar(heading, button('Показать устройства', devices), forget), hint, list);
			accounts.appendChild(box); accountBoxes.set(id, box);
			return devices;
		}
		(Array.isArray(state.accounts) ? state.accounts : []).forEach(showAccount);
		const begin = button('Подключить Amazon', async function() {
			if (window.location.protocol !== 'https:') throw new Error('Откройте LuCI по HTTPS для привязки Amazon.');
			const login = await call('login');
			const link = E('a', { 'href':login.url, 'target':'_blank', 'rel':'noopener noreferrer', 'class':'btn cbi-button' }, 'Открыть Amazon ↗');
			signIn.replaceChildren(bar(link), note('После входа скопируйте весь адрес новой страницы из адресной строки браузера. Вернитесь сюда и вставьте его в течение 10 минут. Адрес секретный, не отправляйте его в чат.'));
			const url = text(signIn, 'Адрес после входа', '', '', 'password');
			signIn.appendChild(bar(button('Завершить привязку', async function() {
				if (!url.value.trim()) throw new Error('Вставьте адрес страницы после входа.');
				const req = { id:login.login, url:url.value.trim() };
				url.value = '';
				const reply = await call('link', req);
				signIn.replaceChildren();
				await showAccount(reply.account)();
			}, 'cbi-button-positive'), button('Отмена', function() { signIn.replaceChildren(); })));
		}, 'cbi-button-action');
		begin.disabled = !secure;
		amazon.append(accounts, bar(begin), signIn);
		const storage = section('3. Хранилище');
		const dir = text(storage, 'Папка на NanoPi', state.suggested || cfg.data_dir, 'Предложенная папка создаётся при сохранении. При смене пути очередь не переносится.');
		const drives = bar();
		(Array.isArray(state.storage) ? state.storage : []).forEach(function(opt) {
			const b = button('', function() { dir.value = opt.path; });
			b.textContent = (opt.path === '/opt/kindlebot/data' ? 'Системный раздел' : opt.path) + ' · свободно ' + opt.free + ' МиБ';
			drives.appendChild(b);
		});
		storage.appendChild(drives);
		const extra = E('details', { 'class':'cbi-section' }, [E('summary', {}, 'Дополнительно')]);
		const manual = cfg.local_api_dir && cfg.local_api_dir !== '/opt/kindlebot-telegram';
		const local = manual ? text(extra, 'Каталог стороннего Bot API', cfg.local_api_dir, 'Для перехода на встроенный сервер сначала отключите сторонний API.') : null;
		const max = integer(extra, 'Исходник, МиБ', cfg.max_local_mb, 1, 4096);
		const queue = integer(extra, 'Очередь, МиБ', cfg.max_queue_mb, 1, 1048576);
		const workers = integer(extra, 'Обработчики', cfg.workers, 1, 4);
		const nice = integer(extra, 'Приоритет nice', cfg.nice, 0, 19);
		const timeout = integer(extra, 'Конвертация, секунд', cfg.conversion_timeout_sec, 10, 86400);
		const image = text(extra, 'Образ Calibre', cfg.converter_image, 'Оставьте пустым, если не используете Docker.');
		const memory = text(extra, 'Память Calibre', cfg.converter_memory);
		const family = section('4. Семейный доступ');
		const fc = cfg.family && cfg.family.group ? cfg.family : {};
		const access = choice(family, 'Кто может отправлять книги', [['ids','Список Telegram ID'],['group','Только участники группы']]);
		access.value = fc.group < 0 ? 'group' : 'ids';
		const familyOptions = E('div');
		familyOptions.appendChild(note('Первый Telegram ID в настройках — владелец. В семейном режиме он тоже должен состоять в группе. Назначьте бота администратором закрытой группы. Отправьте от своего имени /group в этой группе и скопируйте ID с минусом.'));
		const group = text(familyOptions, 'ID группы', fc.group || '');
		const groupNote = note();
		function groupNumber() {
			const raw = group.value.trim();
			if (!/^-[1-9]\d*$/.test(raw) || !Number.isSafeInteger(Number(raw))) throw new Error('Нужен отрицательный ID группы Telegram.');
			return Number(raw);
		}
		familyOptions.append(bar(button('Проверить группу', async function() {
			groupNote.textContent = '';
			const info = await call('family-group', {group:groupNumber()});
			groupNote.textContent = 'Группа подтверждена · ' + info.title;
		})), groupNote);
		group.addEventListener('input', function(){ groupNote.textContent=''; });
		const device = choice(familyOptions, 'Семейный Kindle', []);
		function listReaders() {
			const previous = device.value || fc.target;
			const keys = [];
			device.replaceChildren(E('option',{value:''},'Выберите устройство'));
			selections.forEach(function(row,key) {
				if (!row.check.checked) return;
				keys.push(key);
				const option = E('option',{value:key});
				option.textContent = row.name.value;
				device.appendChild(option);
			});
			device.value = keys.includes(previous) ? previous : keys.length === 1 ? keys[0] : '';
		}
		amazon.addEventListener('change', listReaders);
		familyOptions.appendChild(bar(button('Обновить список Kindle',listReaders)));
		function flag(label,checked) {
			const box = E('input',{type:'checkbox'});
			box.checked = checked;
			return field(familyOptions,label,box);
		}
		const familyHistory = flag('Общая история отправок',fc.history !== false);
		const familyInbox = flag('Доступ участников к папке inbox',!!fc.inbox);
		const familySearch = flag('Поиск через общий аккаунт Z-Library',!!fc.search);
		const familyQueries = flag('Общая история поиска и кэш',fc.queries !== false);
		const daily = integer(familyOptions,'Запросов на скачивание на человека за 24 ч',fc.daily || 0,0,1000);
		familyOptions.appendChild(note('0 отключает личное ограничение. Лимит сервиса остаётся общим. Избранные книги видны всей группе. Заказанные документы попадут в облачную библиотеку Amazon. На NanoPi работает один обработчик.'));
		family.appendChild(familyOptions);
		function showFamily() {
			familyOptions.hidden = access.value !== 'group';
			workers.disabled = !familyOptions.hidden;
			if (!familyOptions.hidden) { workers.value = '1'; listReaders(); }
			familyQueries.disabled = daily.disabled = !familySearch.checked;
		}
		access.addEventListener('change',showFamily);
		familySearch.addEventListener('change',showFamily);
		showFamily();

		const mt = E('details', {id:'kindlebot-telegram'}, [E('summary', {}, 'Общая сессия Telegram · MTProto')]);
		family.appendChild(mt);
		if (!writable) {
			mt.appendChild(note('Для подключения Telegram войдите в LuCI с правами администратора.'));
		} else if (!secure) {
			mt.append(note('Для входа по QR-коду откройте LuCI по HTTPS. Возможно, потребуется повторно войти в LuCI.'),
				bar(E('a',{class:'btn cbi-button cbi-button-positive',href:httpsURL+'#kindlebot-telegram',referrerpolicy:'no-referrer'},'Перейти к входу по HTTPS')));
		} else {
			const mtForm = E('fieldset'), mtStatus = note('Проверяем состояние сессии…');
			const prompt = E('div', {class:'kdb-confirm'}), challenge = E('div');
			const requirements = note();
			mtForm.appendChild(E('strong',{},'Вход по QR-коду · v3.6.3'));
			const personal = text(mtForm,'Персональный бот Z-Library','','Укажите @имя. Не вводите токен бота.');
			const mtID = text(mtForm,'api_id приложения','');
			mtID.inputMode = 'numeric';
			const mtHash = text(mtForm,'api_hash приложения','','','password');
			mtForm.appendChild(E('a',{href:'https://my.telegram.org/apps',target:'_blank',referrerpolicy:'no-referrer',rel:'noopener noreferrer'},'Моё приложение Telegram ↗'));

			// A tab may be reloaded while waiting for the QR code. Retain only
			// its short-lived polling ticket. Never store the picture or password.
			const ticketKey = 'kindlebot.mt.pending';
			let ticket = '', lastQR = '', asking = false, mtTimer, revision = 0, failures = 0;
			let busy = false, linked = false, sending = false, confirming = '', savedKeys = null;
			try {
				const pending = JSON.parse(window.sessionStorage.getItem(ticketKey));
				if (pending && pending.until > Date.now()) ticket = pending.id;
				else window.sessionStorage.removeItem(ticketKey);
			} catch(e) { /* storage can be disabled */ }
			function remember(id) {
				ticket = id;
				try {
					if (id) window.sessionStorage.setItem(ticketKey,JSON.stringify({id:id,until:Date.now()+240000}));
					else window.sessionStorage.removeItem(ticketKey);
				} catch(e) { /* keep polling in memory */ }
			}
			function reveal(el) {
				if (el.scrollIntoView) el.scrollIntoView({block:'nearest'});
			}
			function resetChallenge() {
				lastQR = '';
				asking = false;
				challenge.replaceChildren();
			}
			function showStatus(message, failed) {
				mtStatus.textContent = message;
				mtStatus.classList.toggle('kdb-problem',!!failed);
			}
			// These controls share one state, including the time between RPC
			// calls. A generic button's finally() must not re-enable a busy login.
			function mtButton(label, fn, primary) {
				return E('button',{type:'button',class:'btn cbi-button'+(primary?' cbi-button-positive':''),
					click:function(ev) { ev.preventDefault(); if (!sending) fn(); }
				},label);
			}
			function controls() {
				mtForm.disabled = sending || busy || !!confirming;
				mtForm.hidden = linked || busy;
				actions.hidden = !!confirming;
				mtLogin.hidden = busy || linked;
				mtCheck.hidden = mtLogout.hidden = mtForget.hidden = busy || !linked;
				for (const b of [mtLogin,mtCheck,mtLogout,mtForget,refreshMT]) b.disabled = sending;
				prompt.hidden = !confirming;
			}
			function closePrompt() {
				confirming = '';
				prompt.replaceChildren();
				controls();
			}
			function ask(action, label, explanation) {
				if (busy || confirming) return;
				confirming = action;
				prompt.replaceChildren(note(explanation),bar(
					mtButton(label,function(){ if (confirming === action) submitMT(action); },true),
					mtButton('Отмена',closePrompt)));
				controls();
				reveal(prompt);
			}
			// Keep prerequisites separate from the asynchronous session status.
			// A late mt-status response must not erase the reason a login was blocked.
			function checkLogin(attempt) {
				const issues = [];
				const owner = users.value.trim().split(/[,;\s]+/)[0];
				if (!owner || String((cfg.allowed_users || [])[0]) !== owner)
					issues.push('Укажите Telegram ID владельца первым и сохраните настройки.');
				if (!fc.search || access.value!=='group' || !familySearch.checked || String(fc.group)!==group.value.trim())
					issues.push('Выберите группу, включите «Поиск через общий аккаунт Z-Library» и нажмите «Сохранить и запустить».');
				if (!/^@?[a-z][a-z0-9_]{1,28}bot$/i.test(personal.value.trim()))
					issues.push('Укажите @имя персонального бота Z-Library. Имя должно заканчиваться на bot.');
				const id = mtID.value.trim(), hash = mtHash.value.trim();
				if (id || hash) {
					if (!/^[1-9]\d{0,9}$/.test(id) || Number(id) > 2147483647)
						issues.push('Введите числовой api_id приложения Telegram.');
					if (!/^[a-f0-9]{32}$/i.test(hash))
						issues.push('Введите api_hash из 32 символов (0–9 и a–f).');
				} else if (savedKeys === false) {
					issues.push('На NanoPi нет ключей приложения Telegram. Для QR-кода нужны api_id и api_hash с my.telegram.org/apps. Токен BotFather не подходит.');
				} else if (savedKeys === null) {
					issues.push('Пока нет данных о ключах на NanoPi. Дождитесь ответа или введите api_id и api_hash приложения Telegram.');
				}
				const lines = issues.map(function(item){return '• '+item;});
				if (savedKeys && !id && !hash) lines.unshift('Используем ключи локального Bot API с NanoPi. Оставьте оба поля пустыми.');
				if (!issues.length) lines.push('Можно создать QR-код.');
				else if (attempt) lines.unshift('Запрос QR-кода не отправлен.');
				requirements.textContent = lines.join('\n');
				requirements.classList.toggle('kdb-problem',issues.length > 0);
				return !issues.length;
			}
			for (const el of [users,group,personal,mtID,mtHash,access,familySearch])
				el.addEventListener('input',function(){checkLogin(false);});
			const mtLogin = mtButton('Создать QR-код',function(){
				if (linked || busy || confirming) return;
				if (!checkLogin(true)) { reveal(requirements); return; }
				submitMT('mt-login',{bot_name:personal.value.trim(),login:{api_id:mtID.value.trim(),api_hash:mtHash.value.trim()}});
			},true);
			mtForm.appendChild(E('div',{class:'kdb-confirm'},[
				note('Подключайте только аккаунт владельца. После сканирования NanoPi получит доступ к облачным чатам Telegram. Участники группы смогут искать и заказывать книги от вашего имени. Убедитесь, что совместное использование разрешено.'),
				requirements,bar(mtLogin)
			]));
			checkLogin(false);
			const mtCheck = mtButton('Проверить сессию',function(){submitMT('mt-check');});
			const mtLogout = mtButton('Завершить сессию',function(){
				ask('mt-logout','Завершить для всей группы','Завершить сессию Telegram на NanoPi для всей группы?');
			});
			const mtForget = mtButton('Удалить локальную сессию',function(){
				ask('mt-forget','Удалить с роутера','Сначала завершите сессию NanoPi в Telegram → Настройки → Устройства. Удалить данные входа с роутера без обращения к Telegram?');
			});
			const refreshMT = mtButton('Обновить состояние',mtPoll);
			const actions = bar(mtCheck,mtLogout,mtForget,refreshMT);
			mt.append(mtForm,actions,prompt,mtStatus,challenge);
			controls();

			function updateChallenge(s) {
				if (s.password) {
					if (asking) return;
					resetChallenge();
					asking = true;
					const pass = text(challenge,'Облачный пароль Telegram','','','password');
					challenge.appendChild(mtButton('Подтвердить вход',function(){
						if (!pass.value) { showStatus('Введите облачный пароль Telegram.',true); return; }
						const secret = pass.value;
						pass.value = '';
						submitMT('mt-password',{id:ticket,password:secret});
					},true));
					reveal(challenge);
				} else if (s.qr) {
					if (lastQR === s.qr) return;
					const first = !lastQR;
					resetChallenge();
					lastQR = s.qr;
					const instruction = note('На телефоне откройте Telegram → Настройки → Устройства → Подключить устройство. Отсканируйте код с этого экрана. Не пересылайте его.');
					const img = E('img',{src:'data:image/png;base64,'+s.qr,alt:'QR для подключения NanoPi',
						style:'width:18rem;max-width:100%;image-rendering:pixelated;background:white'});
					img.addEventListener('error',function(){
						instruction.textContent = 'Браузер не смог показать QR-код. Обновите состояние или откройте LuCI по HTTPS в другом браузере.';
					});
					if (first) img.addEventListener('load',function(){reveal(challenge);});
					challenge.replaceChildren(instruction,img);
				} else resetChallenge();
			}
			function later() {
				mtTimer = window.setTimeout(function() {
					if (root.isConnected !== false && mt.open) mtPoll();
				},2000);
			}
			async function mtPoll() {
				window.clearTimeout(mtTimer);
				if (sending) return;
				const seq = ++revision;
				try {
					const s = await call('mt-status',{id:ticket});
					if (seq !== revision) return;
					failures = 0;
					linked = !!s.linked;
					busy = !!s.busy;
					if (busy || linked) closePrompt();
					controls();
					savedKeys = !!s.saved;
					mtID.placeholder = mtHash.placeholder = savedKeys ? 'Можно использовать сохранённые данные' : '';
					checkLogin(false);
					if (!busy) {
						const expired = ticket && !s.message && !linked;
						remember('');
						resetChallenge();
						showStatus(expired ? 'Время входа истекло. Создайте новый QR-код.' :
							(linked ? 'Подключено · @' + s.bot : 'Нет активной сессии') + (s.message ? '\n'+s.message : ''), expired);
						return;
					}
					if (s.own === false || !ticket) {
						remember('');
						resetChallenge();
						showStatus('Уже выполняется другая операция. Вернитесь во вкладку, где начали вход, или дождитесь завершения.'+
							(s.expires_in ? ' Ожидание до '+s.expires_in+' с.' : ''));
					} else {
						showStatus(s.message || 'Ожидаем ответ Telegram…');
						updateChallenge(s);
					}
					later();
				} catch(e) {
					if (seq !== revision) return;
					const retry = !!ticket && ++failures <= 3;
					showStatus((e.message || 'Нет ответа от LuCI.')+(retry ? ' Повторяю проверку…' : ' Нажмите «Обновить состояние».'),true);
					if (retry) later();
					else resetChallenge();
				}
			}
			async function submitMT(action,params) {
				if (sending) return;
				window.clearTimeout(mtTimer);
				++revision;
				sending = true;
				closePrompt();
				try {
					if (action==='mt-login') mtHash.value = '';
					showStatus(action==='mt-login'?'Запрашиваем QR-код у Telegram…':'Выполняем запрос…');
					reveal(mtStatus);
					const started = await call(action,params);
					if (started.ticket) {
						remember(started.ticket);
						busy = true;
					}
					if (action==='mt-password') resetChallenge();
				} catch(e) {
					if (action==='mt-login') checkLogin(false);
					showStatus(e.message || 'Не удалось выполнить запрос. Проверьте соединение с LuCI.',true);
					reveal(mtStatus);
					return;
				} finally {
					sending = false;
					controls();
				}
				await mtPoll();
			}
			mt.addEventListener('toggle',function(){
				if (mt.open) mtPoll();
				else { window.clearTimeout(mtTimer); ++revision; closePrompt(); resetChallenge(); }
			});
		}
		const coverSettings = E('details', {class:'cbi-section'}, [E('summary', {}, 'Поиск обложек')]);
		coverSettings.appendChild(note('Open Library, Apple Books и Wikidata работают без ключей. Для подключения дополнительных каталогов сохраните их ключи и нажмите «Сохранить и запустить».'));
		const keys = {};
		const clearKeys = {};
		if (!secure) coverSettings.appendChild(note('Для изменения ключей откройте LuCI по HTTPS.'));
		else for (const id of ['google','hardcover']) {
			const label = catalogNames[id];
			const input = text(coverSettings, id === 'google' ? 'Ключ Google Books API' : 'Токен Hardcover', '', '', 'password');
			keys[id] = input;
			input.maxLength = id === 'google' ? 256 : 4096;
			if (sources.includes(id)) {
				input.placeholder = 'Ключ сохранён · для замены введите новый';
				const clear = E('input',{type:'checkbox'});
				clearKeys[id] = clear;
				field(coverSettings,'Удалить ключ ' + label,clear);
				clear.addEventListener('change',function(){input.disabled = clear.checked;});
			}
			coverSettings.appendChild(E('a',{href:id === 'google' ? 'https://console.cloud.google.com/apis/library/books.googleapis.com' :
				'https://hardcover.app/account/api',target:'_blank',referrerpolicy:'no-referrer',rel:'noopener noreferrer'},label + ' ↗'));
		}
		function familySettings(targets) {
			if (access.value !== 'group') return {group:0};
			if (!device.value && Object.keys(targets).length===1) device.value=Object.keys(targets)[0];
			if (!targets[device.value]) throw new Error('Выберите семейный Kindle из отмеченных устройств.');
			if (!Number.isInteger(Number(daily.value)) || Number(daily.value)<0 || Number(daily.value)>1000)
				throw new Error('Проверьте лимит запросов на скачивание.');
			return {group:groupNumber(),target:device.value,search:familySearch.checked,history:familyHistory.checked,
				queries:familyQueries.checked,inbox:familyInbox.checked,daily:Number(daily.value)};
		}
		async function save(apply) {
			const invalid = extra.querySelector('input:invalid');
			if (invalid) { extra.open = true; invalid.reportValidity(); return; }
			const ids = users.value.trim().split(/[,;\s]+/);
			if (ids.some(function(v) { return !/^[1-9]\d*$/.test(v) || !Number.isSafeInteger(Number(v)); }))
				throw new Error('Введите числовой Telegram ID.');
			const targets = {};
			selections.forEach(function(row, key) {
				if (row.check.checked) targets[key] = { account:row.device.account, serial:row.device.serial, label:row.name.value.trim() };
			});
			if (apply && !Object.keys(targets).length) throw new Error('Подключите Amazon и отметьте хотя бы один Kindle.');
			const conf = Object.assign({}, cfg, { family:familySettings(targets), targets:targets, telegram_token:token.value.trim(), allowed_users:ids.map(Number),
				local_api_dir:local ? local.value.trim() : cfg.local_api_dir, data_dir:dir.value.trim(), max_local_mb:Number(max.value), max_queue_mb:Number(queue.value),
				workers:Number(workers.value), nice:Number(nice.value), conversion_timeout_sec:Number(timeout.value),
				converter_image:image.value.trim(), converter_memory:memory.value.trim() });
			if (secure) {
				conf.cover_keys = {};
				for (const id of Object.keys(keys)) {
					if (clearKeys[id] && clearKeys[id].checked) conf.cover_keys['clear_'+id] = true;
					else if (keys[id].value.trim()) conf.cover_keys[id] = keys[id].value.trim();
				}
			}
			state = checked(await saveConfig(JSON.stringify(conf), state.revision));
			for (const input of Object.values(keys)) input.value = '';
			token.value = ''; token.placeholder = 'Токен сохранён';
			if (apply) checked(await control('restart'));
			notify(apply ? 'Настройки сохранены. Служба запускается.' : 'Сохранено. Для применения перезапустите службу.', 'info');
			window.setTimeout(function() { window.location.reload(); }, 1200);
		}
		configPage.append(telegram, amazon, storage, family, coverSettings, extra, bar(button('Сохранить и запустить', function() { return save(true); }, 'cbi-button-apply'),
			button('Сохранить', function() { return save(false); })));
		const service = E('details', { 'class':'cbi-section' }, [E('summary', {}, 'Управление службой'), commands]);
		const system = note();
		service.appendChild(system);
		root.appendChild(service);
		function display(s) {
			current = checked(s);
			health.textContent = (s.running ? '● Работает' : '○ Остановлен') + '  ·  Автозапуск ' + (s.enabled ? 'включён' : 'выключен');
			system.textContent = s.system + (s.free == null ? '' : '\nСвободно на диске — ' + s.free + ' МиБ');
			blocked.hidden = !!s.running && !!Object.keys(saved).length;
			uploadPage.disabled = !writable || !blocked.hidden;
			commands.replaceChildren();
			if (!writable) return;
			function action(title, op) {
				commands.appendChild(button(title, async function() {
					checked(await control(op));
					await new Promise(function(done) { window.setTimeout(done, 1000); });
					await refresh();
				}));
			}
			if (s.running) { action('Перезапустить', 'restart'); action('Остановить', 'stop'); }
			else action('Запустить', 'start');
			action(s.enabled ? 'Выключить автозапуск' : 'Включить автозапуск', s.enabled ? 'disable' : 'enable');
		}
		function refresh() { return getStatus().then(display); }
		display(current);
		const openMT = secure && window.location.hash === '#kindlebot-telegram';
		tab(openMT || !current.running || !Object.keys(saved).length);
		if (openMT) {
			mt.open = true;
			window.setTimeout(function(){ if (mt.scrollIntoView) mt.scrollIntoView({block:'start'}); },0);
		}
		return root;
	},
	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
