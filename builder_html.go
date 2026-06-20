package main

// builderHTML is the self-contained Scenario Composer UI served by -builder. It
// authors an impair scenario (seed + ordered impairment cells) and shows the
// REAL engine's realized decision log live via /api/preview — matching the
// Signal Bench instrument aesthetic.
const builderHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Transit-WPT · Scenario Composer</title>
<style>
  :root {
    --bg:#fcfcfa; --panel:#ffffff; --panel2:#f7f7f3; --line:#e6e6e0; --line2:#cdccc4;
    --ink:#17191e; --ink2:#000000; --muted:#646a72; --faint:#9aa0a6;
    --accent:#e5341e; --phos:#1f8a4e; --phos-dim:#4a8f68; --amber:#a8700a; --red:#d72a1e; --cyan:#1f61c9; --blue:#1f61c9;
    --mono:ui-monospace,"SF Mono","JetBrains Mono","Cascadia Code",Menlo,Consolas,monospace;
    --sans:"Helvetica Neue",Helvetica,Arial,system-ui,-apple-system,sans-serif;
  }
  * { box-sizing:border-box; }
  html,body { margin:0; }
  body {
    background:var(--bg);
    color:var(--ink); font-family:var(--sans); font-size:13px; line-height:1.55; -webkit-font-smoothing:antialiased; letter-spacing:0;
    padding:2rem 1.8rem 4rem;
  }
  .wrap { max-width:1320px; margin:0 auto; }
  .mast { display:flex; align-items:baseline; gap:1rem; flex-wrap:wrap; border-bottom:1px solid var(--ink2); padding-bottom:1rem; margin-bottom:1.5rem; }
  .kicker { font-size:.6rem; letter-spacing:.32em; color:var(--accent); text-transform:uppercase; font-weight:600; }
  .title { font-size:1.9rem; font-weight:800; letter-spacing:-.02em; color:var(--ink2); margin:0; }
  .title b { color:var(--accent); }
  .det { font-size:.64rem; color:var(--muted); letter-spacing:.1em; margin-left:auto; text-transform:uppercase; }

  .cols { display:grid; grid-template-columns:minmax(0,440px) minmax(0,1fr); gap:1.4rem; align-items:start; }
  @media (max-width:900px){ .cols{ grid-template-columns:1fr; } }
  .pane { border:1px solid var(--line); background:var(--panel); }
  .pane > h2 { margin:0; font-size:.62rem; letter-spacing:.22em; color:var(--muted); text-transform:uppercase; padding:.7rem .9rem; border-bottom:1px solid var(--line); background:var(--panel2); }
  .body { padding:.95rem; }

  .topgrid { display:grid; grid-template-columns:1fr auto auto; gap:.6rem; align-items:end; margin-bottom:.8rem; }
  label { display:block; font-size:.56rem; letter-spacing:.14em; color:var(--muted); text-transform:uppercase; margin-bottom:.28rem; }
  input, select, textarea { font-family:var(--mono); font-size:.78rem; background:var(--panel); color:var(--ink2); border:1px solid var(--line2); padding:.42rem .5rem; width:100%; border-radius:0; }
  input:focus, select:focus, textarea:focus { outline:none; border-color:var(--accent); box-shadow:0 0 0 1px var(--accent); }
  input[type=number] { width:5.2rem; text-align:right; font-variant-numeric:tabular-nums; }
  .iconbtn { cursor:pointer; background:var(--panel); border:1px solid var(--line2); color:var(--ink2); padding:.4rem .55rem; font-size:.85rem; border-radius:0; }
  .iconbtn:hover { border-color:var(--ink2); }
  .row { display:flex; gap:.6rem; align-items:end; }

  .palette { display:flex; flex-wrap:wrap; gap:.4rem; margin:.6rem 0 .9rem; padding-top:.7rem; border-top:1px solid var(--line); }
  .chip { cursor:pointer; font-size:.6rem; letter-spacing:.08em; text-transform:uppercase; padding:.34rem .6rem; border:1px solid var(--line2); color:var(--ink); background:var(--panel); transition:.12s; border-radius:0; }
  .chip:hover { border-color:var(--ink2); color:var(--ink2); }
  .chip .plus { color:var(--accent); margin-right:.25em; }

  .stages { display:flex; flex-direction:column; gap:.6rem; }
  .stage { border:1px solid var(--line); background:var(--panel); }
  .stage-head { display:flex; align-items:center; gap:.5rem; padding:.45rem .6rem; border-bottom:1px solid var(--line); background:var(--panel2); }
  .stage-head .idx { font-size:.58rem; color:var(--faint); letter-spacing:.1em; font-family:var(--mono); }
  .stage-head .nm { font-size:.64rem; letter-spacing:.14em; color:var(--ink2); text-transform:uppercase; font-weight:700; }
  .stage-head .sp { margin-left:auto; display:flex; gap:.3rem; }
  .minibtn { cursor:pointer; background:transparent; border:1px solid var(--line2); color:var(--muted); font-size:.7rem; padding:.05rem .4rem; line-height:1.4; border-radius:0; }
  .minibtn:hover { color:var(--ink2); border-color:var(--ink2); }
  .minibtn.del:hover { color:var(--red); border-color:var(--red); }
  .fields { display:grid; grid-template-columns:repeat(auto-fill,minmax(110px,1fr)); gap:.5rem .7rem; padding:.6rem; }
  .field.wide { grid-column:1/-1; }

  .empty-stages { color:var(--faint); font-size:.72rem; text-align:center; padding:1.2rem .5rem; line-height:1.7; border:1px dashed var(--line2); }

  /* preview */
  .status-line { display:flex; align-items:center; gap:.6rem; margin-bottom:.8rem; font-size:.72rem; }
  .pill { font-size:.58rem; letter-spacing:.12em; padding:.2rem .55rem; border:1px solid; border-radius:0; }
  .pill.ok { color:var(--phos); border-color:var(--phos); }
  .pill.bad { color:var(--red); border-color:var(--red); }
  .err-msg { color:var(--red); font-size:.72rem; }
  .leds { display:grid; grid-template-columns:repeat(auto-fit,minmax(86px,1fr)); gap:1px; background:var(--line); border:1px solid var(--line); margin-bottom:1rem; }
  .led { background:var(--panel); padding:.6rem .65rem; position:relative; }
  .led::after { content:""; position:absolute; left:0; top:0; bottom:0; width:2px; background:var(--c,var(--phos)); }
  .led .k { font-size:.5rem; letter-spacing:.12em; color:var(--muted); text-transform:uppercase; }
  .led .v { font-size:1.25rem; font-weight:700; color:var(--ink2); font-family:var(--mono); font-variant-numeric:tabular-nums; letter-spacing:-.02em; }
  .led .v small { font-size:.6rem; color:var(--muted); }

  .strip-h { font-size:.54rem; letter-spacing:.18em; color:var(--faint); text-transform:uppercase; margin:.2rem 0 .4rem; display:flex; justify-content:space-between; }
  .strip { display:flex; align-items:flex-end; gap:1px; height:84px; padding:0 0 1px; background:var(--panel2); border:1px solid var(--line); border-bottom:1px solid var(--line2); overflow:hidden; }
  .strip .b { flex:1 1 0; min-width:1px; align-self:flex-end; transition:filter .1s; }
  .strip .b.f { background:var(--phos); }
  .strip .b.d { background:var(--red); height:100% !important; }
  .strip .b:hover { filter:brightness(.82); }
  .scale { display:flex; justify-content:space-between; font-size:.52rem; color:var(--faint); letter-spacing:.04em; margin-top:.25rem; font-family:var(--mono); }
  .hover-read { font-size:.68rem; color:var(--muted); min-height:1.3em; margin-top:.35rem; font-variant-numeric:tabular-nums; font-family:var(--mono); }
  .hover-read b { color:var(--ink2); }

  .droplist { margin-top:1rem; }
  .droplist .dl-h { font-size:.54rem; letter-spacing:.18em; color:var(--faint); text-transform:uppercase; margin-bottom:.4rem; }
  .dl-box { font-size:.72rem; color:var(--red); background:var(--panel2); border:1px solid var(--line); padding:.55rem .65rem; max-height:90px; overflow:auto; word-spacing:.2em; line-height:1.7; font-family:var(--mono); }
  .dl-box .none { color:var(--phos); }

  .jsonpane { margin-top:1.4rem; }
  .jsonpane .body { padding:.9rem; }
  .jsonpane textarea { height:200px; resize:vertical; line-height:1.5; tab-size:2; white-space:pre; overflow:auto; }
  .jbar { display:flex; gap:.5rem; margin-top:.6rem; }
  .btn { cursor:pointer; font-size:.6rem; letter-spacing:.1em; text-transform:uppercase; padding:.44rem .8rem; border:1px solid var(--line2); background:var(--panel); color:var(--ink); transition:.12s; border-radius:0; }
  .btn:hover { border-color:var(--ink2); color:var(--ink2); }
  .btn.primary { color:#fff; background:var(--accent); border-color:var(--accent); }
  .jbar .msg { margin-left:auto; font-size:.62rem; color:var(--phos); align-self:center; opacity:0; transition:opacity .2s; letter-spacing:.1em; }
  .jbar .msg.show { opacity:1; }
</style>
</head>
<body>
<div class="wrap">
  <header class="mast">
    <div>
      <div class="kicker">Impair · Transit-WPT</div>
      <h1 class="title">SCENARIO·<b>COMPOSER</b></h1>
    </div>
    <div class="det">author → realize · deterministic engine, live</div>
  </header>

  <div class="cols">
    <div class="pane">
      <h2>Compose</h2>
      <div class="body">
        <div class="topgrid">
          <div><label>name</label><input id="f-name" placeholder="untitled" autocomplete="off"></div>
          <div><label>seed</label><div class="row"><input id="f-seed" type="number" value="1"><button class="iconbtn" id="f-dice" title="random seed">⟲</button></div></div>
          <div><label>packets</label><input id="f-pkts" type="number" value="256" min="16" max="2048"></div>
        </div>
        <div><label>load example</label><select id="f-ex"><option value="">— choose —</option></select></div>

        <div class="palette" id="palette"></div>
        <div class="stages" id="stages"></div>
      </div>
    </div>

    <div class="pane">
      <h2>Realized — bit-deterministic decision log</h2>
      <div class="body">
        <div class="status-line"><span class="pill ok" id="status">VALID</span><span class="err-msg" id="errmsg"></span></div>
        <div class="leds" id="leds"></div>
        <div class="strip-h"><span>per-packet fate · forward (height ∝ delay) / <span style="color:var(--red)">drop</span></span><span id="strip-n"></span></div>
        <div class="strip" id="strip"></div>
        <div class="scale"><span>seq 1</span><span id="scale-mid"></span><span id="scale-end"></span></div>
        <div class="hover-read" id="hover">hover the strip to inspect a packet's realized fate</div>
        <div class="droplist"><div class="dl-h">realized droplist (forward media)</div><div class="dl-box" id="dropbox"></div></div>
      </div>
    </div>
  </div>

  <div class="pane jsonpane">
    <h2>Scenario JSON · the serialized config (edit to import)</h2>
    <div class="body">
      <textarea id="json" spellcheck="false"></textarea>
      <div class="jbar">
        <button class="btn primary" id="b-apply">Apply JSON ▸</button>
        <button class="btn" id="b-copy">Copy</button>
        <button class="btn" id="b-dl">Download</button>
        <span class="msg" id="jmsg"></span>
      </div>
    </div>
  </div>
</div>

<script>
(function(){
  "use strict";
  // Cell schemas: drive the form, JSON serialization, and round-trip import.
  var CELLS = {
    loss:{nm:"Bernoulli loss", json:"loss", f:[{k:"p",l:"p",d:0.01,step:0.001}]},
    ge:{nm:"Gilbert-Elliott", json:"ge", f:[{k:"p",l:"p · G→B",d:0.02,step:0.001},{k:"r",l:"r · B→G",d:0.5,step:0.01},{k:"h",l:"h · good-keep",d:1,step:0.01},{k:"k",l:"k · bad-keep",d:0,step:0.01}]},
    delay:{nm:"Delay + jitter", json:"delay", f:[{k:"baseMs",l:"base ms",d:30,step:1},{k:"jitterMs",l:"jitter ms",d:0,step:1},{k:"sigmaMs",l:"sigma ms",d:0,step:1},{k:"distribution",l:"dist",d:"uniform",sel:["none","uniform","normal","pareto"]},{k:"correlation",l:"corr",d:0,step:0.01}]},
    reorder:{nm:"Reorder + dup", json:"reorder", f:[{k:"reorderPct",l:"reorder",d:0.03,step:0.001},{k:"gapMs",l:"gap ms",d:5,step:1},{k:"correlation",l:"corr",d:0,step:0.01},{k:"dupPct",l:"dup",d:0,step:0.001}]},
    corrupt:{nm:"Corrupt", json:"corrupt", f:[{k:"pct",l:"pct",d:0.001,step:0.0001}]},
    ratelimit:{nm:"Rate limit", json:"ratelimit", f:[{k:"rateMbps",l:"Mbps",d:8,step:0.5},{k:"queueBytes",l:"queue B",d:64000,step:1000}]},
    droplist:{nm:"Droplist", json:"droplist", f:[{k:"seqs",l:"seqs (1-based, comma)",d:"",list:true,wide:true}]}
  };
  var ORDER=["loss","ge","delay","reorder","corrupt","ratelimit","droplist"];
  var $=function(id){return document.getElementById(id);};
  var S={name:"", seed:1, pkts:256, pipeline:[]};

  function defaults(type){ var st={type:type}; CELLS[type].f.forEach(function(f){ st[f.k]= f.list? "" : (f.sel? f.d : f.d); }); return st; }
  function parseList(s){ return String(s||"").split(/[\s,]+/).filter(Boolean).map(Number).filter(function(n){return !isNaN(n)&&n>0;}); }

  function toScenario(){
    return { name:S.name||undefined, seed:Number(S.seed)||0,
      pipeline:S.pipeline.map(function(st){
        var c=CELLS[st.type], o={};
        c.f.forEach(function(f){ if(f.list) o[f.k]=parseList(st[f.k]); else if(f.sel) o[f.k]=st[f.k]; else o[f.k]=Number(st[f.k])||0; });
        var stage={}; stage[c.json]=o; return stage;
      }) };
  }
  function fromScenario(scn){
    var ns={name:scn.name||"", seed:scn.seed!=null?scn.seed:1, pkts:S.pkts, pipeline:[]};
    (scn.pipeline||[]).forEach(function(stage){
      for(var i=0;i<ORDER.length;i++){ var t=ORDER[i], jk=CELLS[t].json;
        if(stage[jk]!=null){ var st={type:t}, o=stage[jk];
          CELLS[t].f.forEach(function(f){ st[f.k]= f.list? (o[f.k]||[]).join(", ") : (o[f.k]!=null? o[f.k] : f.d); });
          ns.pipeline.push(st); break; } }
    });
    return ns;
  }

  // ── render form ──
  var palette=$("palette");
  ORDER.forEach(function(t){ var b=document.createElement("button"); b.className="chip";
    b.innerHTML='<span class="plus">+</span>'+t; b.onclick=function(){ S.pipeline.push(defaults(t)); renderStages(); sync(); }; palette.appendChild(b); });

  function renderStages(){
    var host=$("stages"); host.innerHTML="";
    if(!S.pipeline.length){ host.innerHTML='<div class="empty-stages">no cells yet — add an impairment from the palette above.<br>cells apply in order: loss → corrupt → reorder → ratelimit → delay.</div>'; return; }
    S.pipeline.forEach(function(st,i){
      var c=CELLS[st.type], el=document.createElement("div"); el.className="stage";
      var h='<div class="stage-head"><span class="idx">'+String(i).padStart(2,"0")+'</span><span class="nm">'+c.nm+'</span><span class="sp">'+
        '<button class="minibtn" data-a="up" '+(i===0?'disabled':'')+'>↑</button>'+
        '<button class="minibtn" data-a="dn" '+(i===S.pipeline.length-1?'disabled':'')+'>↓</button>'+
        '<button class="minibtn del" data-a="rm">✕</button></span></div><div class="fields">';
      c.f.forEach(function(f){
        var id="s"+i+"_"+f.k, val=st[f.k];
        h+='<div class="field'+(f.wide?' wide':'')+'"><label>'+f.l+'</label>';
        if(f.sel){ h+='<select data-i="'+i+'" data-k="'+f.k+'">'+f.sel.map(function(o){return '<option '+(o===val?'selected':'')+'>'+o+'</option>';}).join("")+'</select>'; }
        else if(f.list){ h+='<input data-i="'+i+'" data-k="'+f.k+'" value="'+String(val).replace(/"/g,"&quot;")+'" placeholder="e.g. 10, 11, 12, 40">'; }
        else { h+='<input type="number" step="'+(f.step||1)+'" data-i="'+i+'" data-k="'+f.k+'" value="'+val+'">'; }
        h+='</div>';
      });
      h+='</div>'; el.innerHTML=h;
      el.querySelectorAll("[data-a]").forEach(function(b){ b.onclick=function(){ var a=b.dataset.a;
        if(a==="rm") S.pipeline.splice(i,1);
        else if(a==="up"&&i>0){ var t=S.pipeline[i-1]; S.pipeline[i-1]=S.pipeline[i]; S.pipeline[i]=t; }
        else if(a==="dn"&&i<S.pipeline.length-1){ var t2=S.pipeline[i+1]; S.pipeline[i+1]=S.pipeline[i]; S.pipeline[i]=t2; }
        renderStages(); sync(); }; });
      el.querySelectorAll("[data-i]").forEach(function(inp){ inp.oninput=function(){ S.pipeline[+inp.dataset.i][inp.dataset.k]=inp.value; sync(); }; });
      host.appendChild(el);
    });
  }

  // ── sync: JSON view + debounced preview ──
  var tmr=null;
  function sync(){
    var scn=toScenario();
    $("json").value=JSON.stringify(scn,null,2);
    clearTimeout(tmr); tmr=setTimeout(function(){ preview(scn); }, 140);
  }
  function fmt(n){ return (n===Math.round(n))?String(n):String(Math.round(n*100)/100); }
  function preview(scn){
    fetch("/api/preview?n="+(Number(S.pkts)||256),{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(scn)})
      .then(function(r){return r.json();}).then(render).catch(function(e){ setStatus(false,"preview unreachable: "+e); });
  }
  function setStatus(ok,msg){ var p=$("status"); p.className="pill "+(ok?"ok":"bad"); p.textContent=ok?"VALID":"INVALID"; $("errmsg").textContent=msg||""; }
  function led(host,k,v,unit,c){ var e=document.createElement("div"); e.className="led"; if(c)e.style.setProperty("--c",c);
    e.innerHTML='<div class="k">'+k+'</div><div class="v">'+v+(unit?'<small> '+unit+'</small>':'')+'</div>'; host.appendChild(e); }

  function render(d){
    if(!d.ok){ setStatus(false,d.error); return; }
    setStatus(true,"");
    var st=d.stats, L=$("leds"); L.innerHTML="";
    led(L,"drop %", fmt(st.dropPct), "", st.dropPct>0?"var(--red)":"var(--phos)");
    led(L,"dropped", st.dropped, "", "var(--red)");
    led(L,"forwarded", st.forwarded, "", "var(--phos)");
    led(L,"reordered", st.reordered, "", "var(--amber)");
    led(L,"duplicated", st.duplicated, "", "var(--amber)");
    led(L,"⌀ delay", fmt(st.meanDelayMs), "ms", "var(--cyan)");
    led(L,"max delay", fmt(st.maxDelayMs), "ms", "var(--cyan)");

    var strip=$("strip"); strip.innerHTML="";
    var maxd=Math.max(st.maxDelayMs,1);
    d.fates.forEach(function(f){
      var b=document.createElement("div");
      if(f.disp==="DROP"){ b.className="b d"; b.dataset.t="seq "+f.seq+" · DROP · "+f.reason; }
      else { b.className="b f"; var hpct=18+82*Math.min(f.offMs/maxd,1); b.style.height=hpct+"%"; b.dataset.t="seq "+f.seq+" · FWD · +"+fmt(f.offMs)+" ms"; }
      b.onmouseenter=function(){ var p=b.dataset.t.split(" · "); $("hover").innerHTML="<b>"+p[0]+"</b> · "+p[1]+(p[2]?" · "+p[2]:""); };
      strip.appendChild(b);
    });
    $("strip-n").textContent=d.packets+" packets · seed "+d.seed;
    $("scale-mid").textContent="seq "+Math.round(d.packets/2);
    $("scale-end").textContent="seq "+d.packets;

    var box=$("dropbox");
    if(!d.dropSeqs||!d.dropSeqs.length) box.innerHTML='<span class="none">∅ no drops — every packet forwarded</span>';
    else box.textContent="["+d.dropSeqs.join(", ")+"]";
  }

  // ── header inputs ──
  $("f-name").oninput=function(){ S.name=this.value; sync(); };
  $("f-seed").oninput=function(){ S.seed=this.value; sync(); };
  $("f-pkts").oninput=function(){ S.pkts=this.value; sync(); };
  $("f-dice").onclick=function(){ S.seed=Math.floor(Math.random()*1e9); $("f-seed").value=S.seed; sync(); };

  // ── JSON apply / copy / download ──
  function loadState(ns){ S=ns; $("f-name").value=S.name; $("f-seed").value=S.seed; $("f-pkts").value=S.pkts||256; renderStages(); sync(); }
  function flash(t){ var m=$("jmsg"); m.textContent=t; m.classList.add("show"); setTimeout(function(){m.classList.remove("show");},1400); }
  $("b-apply").onclick=function(){ try{ var scn=JSON.parse($("json").value); var ns=fromScenario(scn); ns.pkts=S.pkts; loadState(ns); flash("applied"); }catch(e){ setStatus(false,"JSON parse: "+e.message); } };
  $("b-copy").onclick=function(){ navigator.clipboard.writeText($("json").value).then(function(){flash("copied");}); };
  $("b-dl").onclick=function(){ var blob=new Blob([$("json").value],{type:"application/json"});
    var a=document.createElement("a"); a.href=URL.createObjectURL(blob); a.download=(S.name||"scenario")+".json"; a.click(); flash("downloaded"); };

  // ── examples ──
  fetch("/api/examples").then(function(r){return r.json();}).then(function(ex){
    var sel=$("f-ex"), names=Object.keys(ex).sort();
    names.forEach(function(n){ var o=document.createElement("option"); o.value=n; o.textContent=n; sel.appendChild(o); });
    sel.onchange=function(){ if(!ex[this.value]) return; var ns=fromScenario(ex[this.value]); ns.pkts=S.pkts; loadState(ns); };
    // seed the composer with the GE burst example so there's something live on open.
    if(ex["lossy-burst"]){ sel.value="lossy-burst"; var ns=fromScenario(ex["lossy-burst"]); ns.pkts=256; loadState(ns); }
    else { renderStages(); sync(); }
  }).catch(function(){ renderStages(); sync(); });
})();
</script>
</body>
</html>
`
