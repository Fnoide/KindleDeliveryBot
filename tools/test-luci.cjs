// Exercise first login, receiver selection and large-file submission with
// stand-ins for the LuCI DOM, rpcd, cgi-io and the Amazon account.
'use strict';
const fs = require('node:fs');
const assert = require('node:assert/strict');
const source = fs.readFileSync('openwrt/luci/kindlebot.js', 'utf8');
const config = JSON.parse(fs.readFileSync('config.example.json'));
const nodes = [], errors = [], events = [];
let saved, running = false, https_port = 443, dialogs = true, writable = true, mtPhase = 'invalid', releaseStatus;
const sessionStorage = Object.assign(new Map(),{
	getItem(key){return this.get(key)||null;},setItem(key,x){this.set(key,x);},removeItem(key){this.delete(key);}
});
const timers = new Set();
const tick = () => new Promise(r=>setImmediate(r));
async function poll() {
	assert.equal(timers.size,1);
	const timer=timers.values().next().value;
	timers.delete(timer);
	timer();
	await tick();
}
const location={protocol:'https:',href:'https://192.168.1.1/cgi-bin/luci/admin/services/kindlebot'};
function E(tag, opts = {}, content = []) {
	const el = {
		get value() { return this._value || ''; }, set value(v) { this._value = String(v); },
		tag, opts, style:{}, label: typeof content === 'string' ? content : '',
		children: Array.isArray(content) ? content : [],
		classList: { toggle() {} }, querySelector() { return null; }, addEventListener(name,fn) { this['on'+name]=fn; },
		appendChild(x) {
			if (tag === 'select' && !this.children.length) this.value = x.opts.value;
			this.children.push(x);
		},
		append(...xs) { this.children.push(...xs); },
		get lastChild() { return this.children.at(-1); },
		replaceChildren(...xs) { this.children = xs; }
	};
	nodes.push(el);
	return el;
}
const rpc = {
	declare({method}) {
		return async function(a, b) {
			events.push(method === 'setup' ? a : method);
			if (method === 'get') return { settings:JSON.stringify(config), revision:'1', has_token:!!saved, accounts:saved?['one']:[], suggested:'/opt/kindlebot/data', cover_sources:['ol','apple','wiki','hardcover'] };
			if (method === 'status') return { running, enabled:false, https_port };
			if (method === 'control') { running = true; return {success:true}; }
			if (method === 'save') {
				saved = JSON.parse(a);
				return {revision:'2', settings:a};
			}
			const p = JSON.parse(b);
			if(a==='family-group') {
				assert.equal(p.group,-1009876543210);
				return {title:'Семья'};
			}
			if(a==='mt-login'){
				assert.equal(p.bot_name,'@MyExampleBot');
				if (mtPhase==='stored') {
					assert.deepEqual(p.login,{api_id:'',api_hash:''});
					mtPhase='waiting';
				} else {
					assert.deepEqual(p.login,{api_id:'42',api_hash:'a'.repeat(32)});
				}
				if (mtPhase==='invalid') return {error:'Проверьте api_id и api_hash приложения Telegram.'};
				return {ticket:'qr-test'};
			}
			if(a==='mt-status'){
				if (mtPhase==='delayed') await new Promise(resolve=>{releaseStatus=resolve;});
				if (['invalid','idle','delayed','stored'].includes(mtPhase)) return {busy:false,linked:false,saved:mtPhase==='stored'};
				if (mtPhase==='other') return {busy:true,own:false,expires_in:34};
				assert.equal(p.id,'qr-test');
				if (mtPhase==='rpc-error') throw new Error('RPC unavailable');
				if (mtPhase==='done') return {busy:false,linked:true,bot:'MyExampleBot'};
				return {busy:true,own:true,qr:mtPhase==='qr'?'placeholder':'',password:mtPhase==='password'};
			}
			if(a==='mt-password'){
				assert.deepEqual(p,{id:'qr-test',password:'dummy'});
				mtPhase='done';
				return {success:true};
			}
			if (a === 'local-status') return { busy:false, managed:false };
			if (a === 'local-install') {
				assert.equal(p.login.api_id,'42');
				assert.equal(p.login.api_hash,'a'.repeat(32));
				assert.equal(p.revision,'1');
				return {success:true};
			}
			if (a === 'login') return {login:'login-id', url:'https://www.amazon.com/ap/signin'};
			if (a === 'link') {
				assert.equal(p.id,'login-id');
				return {account:'one'};
			}
			if (a === 'devices') return {targets:{reader:{label:'PW12',serial:'one-device',account:'one'}}};
			if (a === 'formats') {
				if (p.kind === 'book') return {covers:['cover'],formats:[{text:'EPUB',callback_data:'cover'}],hint:'book'};
				const spreads=[{text:'Половины + целиком',callback_data:'both'}];
				const directions=[{text:'Справа налево',callback_data:'rtl'}];
				if(!p.spread)return {spreads,hint:'spread'};
				assert.equal(p.spread,'both');
				if(p.kind==='comic')return {spreads,formats:[{text:'PDF',callback_data:'pdf-both-ltr'}],hint:'test'};
				assert.equal(p.kind,'manga');
				if(!p.direction)return {spreads,directions,hint:'direction'};
				assert.equal(p.direction,'rtl');
				return {spreads,directions,covers:['pdf-both-rtl'],formats:[{text:'PDF',callback_data:'pdf-both-rtl'}],hint:'test'};
			}
			if (a === 'stage') {
				assert.equal(p.name,'test.epub');
				return {id:'preload',path:'/path/test.part',cover_path:'/path/test.cover.part'};
			}
			if (a === 'book-info') {
				assert.equal(p.id,'preload');
				return {query:{title:'Книга',author:'Автор'}};
			}
			if (a === 'cover-search') {
				assert.deepEqual(p.query,{title:'Книга',author:'Автор'});
				if (p.source === 'all') return {results:{hits:[
					{id:100,thumb:'https://covers.openlibrary.org/b/id/100-M.jpg?default=false'},
					{title:'Книга',author:'Автор',ref:'apple:is1-ssl.mzstatic.com/image/thumb/abc',thumb:'https://is1-ssl.mzstatic.com/image/thumb/abc/300x300bb.jpg'}
				],unavailable:['Wikidata']}};
				assert.equal(p.source,'ol');
				return {results:{work:'/works/OL1W',hits:[{id:100}]}};
			}
			if (a === 'cover-editions') {
				assert.equal(p.work,'/works/OL1W');
				return {results:{hits:[{id:100},{id:101}]}};
			}
			if (a === 'upload' && p.id === 'preload') {
				assert.equal(p.cover_ref,'apple:is1-ssl.mzstatic.com/image/thumb/abc');
				assert.equal(p.cover_id,undefined);
				assert.equal(p.cover_size,undefined);
				assert.deepEqual(uploads,['/path/test.part']);
				return {job:44};
			}
			if (a === 'prepare') {
				assert.equal(p.choice.mode,'pdf-both-rtl');
				assert.equal(p.size,180000000);
				assert.equal(p.choice.target,'reader');
				assert.equal(p.cover_size,256);
				return {id:'upload-id', path:'/path/book.part',cover_path:'/path/cover.part'};
			}
			if (a === 'upload') {
				assert.equal(p.id,'upload-id');
				assert.equal(p.cover_size,256);
				assert.deepEqual(uploads,['/path/cover.part','/path/book.part']);
				return {job:43};
			}
			throw new Error(a);
		};
	}
};
const uploads=[];
const request = {
	async post(path, form) {
		assert.equal(path,'/cgi-bin/cgi-upload');
		uploads.push(form.get('filename'));
		return {ok:true,json:()=>({size:form.get('filedata').size})};
	}
};
const view = Function('rpc','request','view','E','L','ui','document','window','FormData',source)(
	rpc, request, {extend:v=>v}, E, {env:{cgi_base:'/cgi-bin',sessionid:'test'},hasViewPermission:()=>writable},
	{addNotification(_,msg,type) { if (type === 'error') errors.push(msg.children[0]); }},
	{createTextNode:v=>v}, {location,sessionStorage,setTimeout(fn,ms){if(ms===2000) timers.add(fn);return fn;},
	clearTimeout(id){timers.delete(id);},confirm(){assert(dialogs,'Unexpected native dialog');return true;}}, class extends Map {append(k,v) {this.set(k,v);}}
);
async function click(label) {
	const btn = nodes.filter(n=>n.label === label).at(-1);
	btn.opts.click({currentTarget:btn,preventDefault(){}});
	await new Promise(r=>setImmediate(r));
	assert.deepEqual(errors,[]);
	assert(!btn.disabled);
}
(async()=>{
	view.render(await view.load());
	const inputs = nodes.filter(n=>n.tag==='input' && !n.opts.accept && !n.maxLength);
	inputs[1].value='123:example'; inputs[2].value='7';
	await click('Подключить Amazon');
	nodes.filter(n=>n.opts.type==='password').at(-1).value='https://www.amazon.com/gp/sendtokindle?example';
	await click('Завершить привязку');
	await click('Сохранить и запустить');
	assert.equal(saved.targets.reader.serial,'one-device');
	assert.equal(saved.data_dir,'/opt/kindlebot/data');
	assert(!saved.smtp && !saved.devices);
	Object.assign(config,saved);
	nodes.length=0;
	view.render(await view.load());
	const file=nodes.find(n=>n.opts.type==='file');
	const [kind, spread, direction, format]=nodes.filter(n=>n.tag==='select');
	file.files=[{name:'manga.cbz',size:180000000}];
	file.onchange();
	assert.equal(format.disabled,true);
	kind.value='comic';
	await kind.onchange();
	assert.equal(format.disabled,true);
	spread.value='both';
	await spread.onchange();
	assert.equal(format.value,'pdf-both-ltr');
	kind.value='manga';
	await kind.onchange();
	assert.equal(spread.value,'');
	assert.equal(format.disabled,true);
	spread.value='both';
	await spread.onchange();
	assert.equal(format.disabled,true);
	direction.value='rtl';
	await direction.onchange();
	assert.equal(format.disabled,false);
	assert.equal(format.value,'pdf-both-rtl');
	const cover = nodes.find(n=>n.opts.accept);
	const fileImage=new Blob(['0'.repeat(256)],{type:'image/png'});
	cover.files=[fileImage];
	cover.onchange();
	assert.equal(nodes.find(n=>n.tag==='img').hidden,false);
	await click('Убрать обложку');
	assert.equal(nodes.find(n=>n.tag==='img').hidden,true);
	cover.files=[fileImage];cover.onchange();
	await click('Отправить');
	assert.equal(cover.value,'');
	assert.equal(nodes.find(n=>n.tag==='img').hidden,true);
	assert.deepEqual(events.slice(-2),['prepare','upload']);
	uploads.length=0;
	file.files=[{name:'test.epub',size:1024}];
	await file.onchange();
	kind.value='book';
	await kind.onchange();
	await click('Заполнить из файла');
	assert.deepEqual(events.slice(-2),['stage','book-info']);
	const control = label => nodes.find(n=>n.tag==='label' && n.children[0].label===label).children[1].children[0];
	const source=control('Где искать');
	assert.deepEqual(source.children.map(c=>c.opts.value),['all','ol','apple','wiki','hardcover']);
	source.value='ol';
	source.onchange();
	await click('Найти обложки');
	assert.deepEqual(events.slice(-2),['cover-search','cover-editions']);
	assert.equal(nodes.some(n=>n.label==='Выбрать №3'),false);
	await click('Выбрать №2');
	assert.match(nodes.find(n=>n.tag==='img').src,/101-M.jpg/);
	source.value='all';
	source.onchange();
	await click('Найти обложки');
	assert(nodes.some(n=>n.tag==='small' && n.label==='Apple Books'));
	assert(nodes.some(n=>n.textContent && n.textContent.includes('Недоступны · Wikidata')));
	await click('Выбрать №2');
	assert.match(nodes.find(n=>n.tag==='img').src,/mzstatic\.com/);
	await click('Отправить');
	assert.deepEqual(events.slice(-2),['cover-search','upload']);
	await click('Проверить состояние');
	const keys = nodes.filter(n=>n.tag==='input' && !n.opts.accept && !n.maxLength);
	keys[3].value='42'; keys[4].value='a'.repeat(32);
	await click('Установить и подключить');
	assert.deepEqual(events.slice(-2),['local-install','local-status']);
	assert.equal(keys[4].value,'');
	assert(!nodes.some(n=>n.label==='Открыть LuCI по HTTPS'));
	const mode = control('Кто может отправлять книги');
	mode.value='group';mode.onchange();
	control('ID группы').value='-1009876543210';
	await click('Проверить группу');
	control('Поиск через общий аккаунт Z-Library').checked=true;
	control('Запросов на скачивание на человека за 24 ч').value='2';
	control('Ключ Google Books API').value='example-key';
	control('Удалить ключ Hardcover').checked=true;
	await click('Сохранить и запустить');
	assert.deepEqual(saved.cover_keys,{google:'example-key',clear_hardcover:true});
	assert.equal(control('Ключ Google Books API').value,'');
	delete saved.cover_keys;
	assert.deepEqual(saved.family,{group:-1009876543210, target:'reader', search:true, history:true, queries:true, inbox:false, daily:2});
	assert.equal(saved.workers,1);
	// The login action and missing settings are visible on opening the form.
	// A late status response must not erase the group warning.
	const notices = () => nodes.filter(n=>n.opts.role==='status').map(n=>n.textContent).join('\n');
	const login = () => nodes.find(n=>n.label==='Создать QR-код');
	dialogs = false;
	mtPhase='delayed';
	const unsaved = nodes.find(n=>n.opts.id==='kindlebot-telegram');
	unsaved.open=true;
	unsaved.ontoggle();
	assert.equal(login().hidden,false);
	assert.match(notices(),/Сохранить и запустить/);
	await click('Создать QR-код');
	assert.match(notices(),/Запрос QR-кода не отправлен/);
	releaseStatus();
	await tick();
	assert.match(notices(),/Сохранить и запустить/);
	assert.match(notices(),/my.telegram.org\/apps/);
	assert(!events.includes('mt-login'));
	Object.assign(config,saved);
	async function openMT() {
		timers.clear();
		nodes.length=0;
		view.render(await view.load());
		const mt = nodes.find(n=>n.opts.id==='kindlebot-telegram');
		mt.open=true;
		if (mt.ontoggle) mt.ontoggle();
		await tick();
		return mt;
	}
	mtPhase='invalid';
	await openMT();
	assert.equal(login().hidden,false);
	assert(!nodes.some(n=>n.label==='Войти по QR-коду'));
	assert.doesNotMatch(notices(),/Сохранить и запустить/);
	assert.match(notices(),/Укажите @имя/);
	assert.match(notices(),/нет ключей приложения Telegram/);
	const personal=control('Персональный бот Z-Library');
	personal.value='@MyExampleBot';
	personal.oninput();
	assert.doesNotMatch(notices(),/Укажите @имя/);
	await click('Создать QR-код');
	assert.match(notices(),/api_id и api_hash/);
	assert(!events.includes('mt-login'));
	const id=control('api_id приложения'), hash=control('api_hash приложения');
	for (const [badId,badHash,reason] of [
		['42','',/api_hash из 32/],['','a'.repeat(32),/числовой api_id/],
		['0042','a'.repeat(32),/числовой api_id/],['2147483648','a'.repeat(32),/числовой api_id/],
		['42','x'.repeat(32),/api_hash из 32/]
	]) {
		id.value=badId;
		hash.value=badHash;
		await click('Создать QR-код');
		assert.match(notices(),reason);
		assert(!events.includes('mt-login'));
	}
	id.value='42';
	hash.value='a'.repeat(32);hash.oninput();
	assert.match(notices(),/Можно создать QR-код/);
	assert(!events.includes('mt-login'));
	await click('Создать QR-код');
	assert.match(notices(),/Проверьте api_id/);
	assert.equal(hash.value,'');
	hash.value='a'.repeat(32);
	mtPhase='waiting';
	await click('Создать QR-код');
	assert.equal(hash.value,'');
	assert.deepEqual(events.slice(-2),['mt-login','mt-status']);
	assert.match(notices(),/Ожидаем ответ Telegram/);
	assert.equal(login().hidden,true);
	assert(!nodes.some(n=>n.opts.alt==='QR для подключения NanoPi'));
	assert.equal([...sessionStorage.values()].some(x=>x.includes('qr-test')),true);
	mtPhase='rpc-error';
	await poll();
	assert.match(notices(),/Повторяю проверку/);
	mtPhase='qr';
	await poll();
	const qr = () => nodes.filter(n=>n.opts.alt==='QR для подключения NanoPi').at(-1);
	assert.equal(qr().opts.src,'data:image/png;base64,placeholder');
	assert(![...sessionStorage.values()].some(x=>x.includes('placeholder')));
	const count=events.filter(e=>e==='mt-login').length;
	await openMT();
	assert.equal(qr().opts.src,'data:image/png;base64,placeholder');
	assert.equal(events.filter(e=>e==='mt-login').length,count);
	mtPhase='password';
	await poll();
	const pass=control('Облачный пароль Telegram');
	pass.value='dummy';
	await click('Подтвердить вход');
	assert.equal(pass.value,'');
	assert.match(notices(),/Подключено · @MyExampleBot/);
	assert.equal(sessionStorage.size,0);
	assert.equal(login().hidden,true);
	mtPhase='other';
	await openMT();
	assert.match(notices(),/Ожидание до 34 с/);
	assert.equal(qr(),undefined);
	mtPhase='idle';
	await poll();
	assert.equal(login().hidden,false);
	mtPhase='stored';
	await openMT();
	assert.match(notices(),/ключи локального Bot API/);
	control('Персональный бот Z-Library').value='@MyExampleBot';
	control('api_id приложения').value='42';
	const before=events.filter(e=>e==='mt-login').length;
	await click('Создать QR-код');
	assert.equal(events.filter(e=>e==='mt-login').length,before);
	control('api_id приложения').value='';
	await click('Создать QR-код');
	assert.deepEqual(events.slice(-2),['mt-login','mt-status']);
	assert.equal(mtPhase,'waiting');
	const startEvents=events.length;
	writable=false;
	await openMT();
	assert(!login());
	assert(!events.slice(startEvents).some(action=>action.startsWith('mt-')));
	writable=true;
	location.protocol='http:';
	location.href='http://192.168.1.1:8080/cgi-bin/luci/admin/services/kindlebot?secret=x#token';
	for (const port of [443,8443]) {
		https_port=port;
		nodes.length=0;
		view.render(await view.load());
		assert.equal(nodes.find(n=>n.label==='Открыть LuCI по HTTPS').opts.href,
			'https://192.168.1.1'+(port===443?'':':8443')+'/cgi-bin/luci/admin/services/kindlebot');
		assert.equal(nodes.find(n=>n.label==='Подключить Amazon').disabled,true);
		assert(!nodes.some(n=>n.label==='Ключ Google Books API' || n.label==='Токен Hardcover'));
		assert(!login());
		assert(nodes.find(n=>n.label==='Перейти к входу по HTTPS').opts.href.endsWith('/kindlebot#kindlebot-telegram'));
		assert.equal(nodes.find(n=>n.opts.type==='password').disabled,true);
	}
	console.log('LuCI setup and upload passed');
})().catch(err=>{console.error(err);process.exitCode=1;});
