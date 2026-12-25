// Isolated Chromium renderer for the real panel; all network requests fixture-only.
const {withPanelBrowser}=require('./test-chromium.cjs'),fs=require('fs'),path=require('path'),assert=require('assert');
const root=path.resolve(__dirname,'../..');
const base={scope:'scoped_listener',coverage:'listener_only',identity:'unverified',enabled:true,total:3,blocked:2,unknown_total:3,unknown_blocked:2};
const device={...base,scope:'global_listener',generation:'b'.repeat(64),identity:'direct_binding_partial',total:7,blocked:4,devices:[{id:11,total:2,blocked:1},{id:22,total:2,blocked:1}]};
const multi={...base,scope:'multiple_listeners',total:8,blocked:3,unknown_total:8,unknown_blocked:3,sources_expected:2,sources_observed:2,active_sources:2,held_sources:0};
const cases=[
 {name:'unavailable',sample:null,label:'Работа фильтра не подтверждена',counts:null},
 {name:'held',sample:{...base,scope:'global_listener',generation:'hold',enabled:false,total:0,blocked:0,unknown_total:0,unknown_blocked:0},label:'Набор правил недоступен. VWARD DNS не пересылает запросы без проверки.',counts:null},
 {name:'global',sample:{...base,scope:'global_listener',generation:'a'.repeat(64)},label:'VWARD DNS фильтрует поступившие запросы',counts:'2 из 3'},
 {name:'scoped',sample:base,label:'VWARD DNS фильтрует поступившие запросы',counts:'2 из 3'},
 {name:'global-direct',sample:device,label:'VWARD DNS фильтрует поступившие запросы',counts:'4 из 7',direct:true},
 {name:'scoped-direct',sample:{...device,scope:'direct_scoped_listener'},label:'VWARD DNS фильтрует поступившие запросы',counts:'4 из 7',direct:true},
 {name:'multi',sample:multi,label:'VWARD DNS фильтрует поступившие запросы',counts:'3 из 8'},
 {name:'partial',sample:{...multi,sources_observed:1,active_sources:1,total:5,blocked:2,unknown_total:5,unknown_blocked:2},label:'VWARD DNS: подтверждена часть слушателей',counts:'2 из 5'},
 {name:'zero',sample:{...base,total:0,blocked:0,unknown_total:0,unknown_blocked:0},label:'Фильтр включён, запросов пока нет',counts:'0 из 0'},
 {name:'off',sample:base,off:true,label:'Компонент выключен',counts:null},
 {name:'listener-off',sample:{...base,enabled:false},label:'Фильтр VWARD DNS выключен',counts:null},
 {name:'multi-off',sample:{...multi,enabled:false,active_sources:0,total:0,blocked:0,unknown_total:0,unknown_blocked:0},label:'Фильтр VWARD DNS выключен',counts:null},
 {name:'partial-off',sample:{...multi,enabled:false,sources_observed:1,active_sources:0,total:0,blocked:0,unknown_total:0,unknown_blocked:0},label:'Работа фильтра не подтверждена',counts:null},
 {name:'false-coverage',sample:{...base,coverage:'all_clients'},label:'Работа фильтра не подтверждена',counts:null},
 {name:'bad-total',sample:{...multi,sources_observed:3},label:'Работа фильтра не подтверждена',counts:null},
 {name:'multi-held',sample:{...multi,enabled:false,active_sources:0,held_sources:1,total:0,blocked:0,unknown_total:0,unknown_blocked:0},label:'Набор правил недоступен. VWARD DNS не пересылает запросы без проверки.',counts:null},
];
withPanelBrowser(async browser=>{
 for(const width of [320,390,1280]){
  for(const tc of cases){
   const tab=await browser.newPage({viewport:{width,height:820}});
   const uncaught=[];tab.on('pageerror',e=>uncaught.push(e.message));
   await tab.route('**/*',async r=>{
    const u=new URL(r.request().url());if(u.hostname!=='vward.fixture')return r.abort();
    if(u.pathname==='/')return r.fulfill({contentType:'text/html',body:fs.readFileSync(path.join(root,'web/index.html'))});
    if(['/assets/vward-console.css','/assets/vward-console.js'].includes(u.pathname))return r.fulfill({contentType:u.pathname.endsWith('.js')?'application/javascript':'text/css',body:fs.readFileSync(path.join(root,'web',u.pathname))});
    const a=u.searchParams.get('action');let j={ok:true};
    if(a==='auth')j={ok:true,enabled:false,logged_in:false};
    if(a==='status')j={ok:true,services:{components:[{id:'ads-privacy-guard',state:tc.off?'off':'on'}]}};
    if(a==='ads-data')j={ok:true,component_enabled:!tc.off,native_filter_enabled:!tc.off,filter_metrics:tc.sample,counts:{blocked:888,review:0,allow:0},sources:[],recent:[]};
    return r.fulfill({contentType:'application/json',body:JSON.stringify(j)})
   });
   await tab.goto('http://vward.fixture/#ads');
   await tab.getByText(tc.label,{exact:true}).first().waitFor({timeout:6000});
   const text=await tab.locator('#content').innerText();
   assert(text.includes('Домены в списке блокировки'));assert(!text.includes('888 из'));
   if(tc.counts){
    assert(text.includes('Заблокировано VWARD DNS'),tc.name);
    assert(text.includes(tc.counts),tc.name);
    assert(text.includes('С запуска; не вся сеть'),tc.name);
    if(tc.direct){
     assert(text.includes('Устройство №11'));assert(text.includes('Устройство №22'));assert(text.includes('1 из 2'));
    }else{
     assert(text.includes('Источник запроса не подтверждён'),tc.name);
     assert(!text.includes('Устройство №'),tc.name);
    }
   }else{
    assert(!text.includes('Заблокировано VWARD DNS'),tc.name);
    assert(!text.includes('VWARD DNS фильтрует поступившие запросы'),tc.name);
   }
   if(tc.name==='partial')assert(text.includes('1 из 2'),tc.name);
   const over=await tab.evaluate(()=>document.documentElement.scrollWidth>innerWidth+1);
   assert(!over,'overflow '+width);assert.deepEqual(uncaught,[]);
   await tab.close();console.log(width+'px '+tc.name+' PASS')
  }
 }
}).catch(e=>{console.error(e.message);process.exit(1)});
