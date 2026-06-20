package main

// moqLiveHTML is the MoQ Live Control console UI: a toxic-stack composer (left)
// driving downlink impairment, and a glass-to-glass monitor (right) showing what
// the headless subscriber receives in real time — fps, keyframes, bitrate,
// delivered-%, and the star signal, A/V SKEW. Drag downlink loss up and watch the
// picture thin out while audio outlives video, the skew gauge sliding into the red.
const moqLiveHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>MoQ Live Control · Signal Bench</title>
<style>
  :root{
    --bg:#06080a; --panel:#0c1014; --panel2:#10151b; --line:#1a232c;
    --ink:#c6d6cb; --ink2:#e9f2ec; --muted:#5f7268; --faint:#37463e;
    --phos:#2fe08a; --phos-dim:#1f9a60; --amber:#f1a52f; --red:#ff4f57; --cyan:#36cfe0; --mag:#ff3d80;
    --mono:ui-monospace,"SF Mono","JetBrains Mono","Cascadia Code",Menlo,Consolas,monospace;
  }
  *{box-sizing:border-box;}
  html,body{margin:0;}
  body{
    background:radial-gradient(120% 80% at 50% -10%, rgba(47,224,138,.06), transparent 60%), var(--bg);
    color:var(--ink); font-family:var(--mono); font-size:13px; line-height:1.5; padding:1.6rem; letter-spacing:.01em;
  }
  body::before{content:"";position:fixed;inset:0;pointer-events:none;z-index:9999;opacity:.5;
    background:repeating-linear-gradient(0deg,rgba(0,0,0,0) 0,rgba(0,0,0,0) 2px,rgba(0,0,0,.18) 3px,rgba(0,0,0,0) 4px);mix-blend-mode:multiply;}
  .wrap{max-width:1280px;margin:0 auto;}
  header{display:flex;align-items:flex-end;justify-content:space-between;gap:1rem;border-bottom:1px solid var(--line);padding-bottom:1rem;margin-bottom:1.4rem;flex-wrap:wrap;}
  .kick{font-size:.62rem;letter-spacing:.4em;color:var(--cyan);text-transform:uppercase;}
  h1{margin:.2rem 0 0;font-size:1.9rem;font-weight:700;color:var(--ink2);letter-spacing:.02em;text-shadow:0 0 18px rgba(47,224,138,.3);}
  h1 b{color:var(--phos);}
  .sub{font-size:.7rem;color:var(--muted);letter-spacing:.1em;text-transform:uppercase;}
  .warn{font-size:.64rem;color:var(--amber);letter-spacing:.06em;text-align:right;max-width:320px;line-height:1.5;}
  .grid{display:grid;grid-template-columns:430px 1fr;gap:1.4rem;align-items:start;}
  @media(max-width:920px){.grid{grid-template-columns:1fr;}}
  .pane{border:1px solid var(--line);background:linear-gradient(180deg,var(--panel2),transparent);}
  .ph{padding:.7rem .95rem;border-bottom:1px solid var(--line);font-size:.62rem;letter-spacing:.24em;text-transform:uppercase;color:var(--cyan);
      background:repeating-linear-gradient(135deg,rgba(54,207,224,.03) 0 8px,transparent 8px 16px);}
  .pb{padding:.95rem;}
  .palette{display:flex;flex-wrap:wrap;gap:.4rem;margin-bottom:.9rem;}
  .palette button{font-family:var(--mono);font-size:.66rem;letter-spacing:.06em;text-transform:uppercase;color:var(--ink);
    background:var(--panel);border:1px solid var(--line);padding:.4rem .6rem;cursor:pointer;transition:.12s;}
  .palette button:hover{border-color:var(--phos-dim);color:var(--phos);box-shadow:0 0 12px -4px var(--phos);}
  .tox{border:1px solid var(--line);margin-bottom:.6rem;background:var(--panel);}
  .tox .th{display:flex;justify-content:space-between;align-items:center;padding:.45rem .6rem;border-bottom:1px solid var(--line);}
  .tox .th .nm{font-size:.72rem;color:var(--ink2);letter-spacing:.04em;}
  .tox .th .id{font-size:.56rem;color:var(--faint);}
  .tox .th button{background:none;border:none;color:var(--red);cursor:pointer;font-size:.9rem;line-height:1;}
  .tox .tp{padding:.5rem .6rem;}
  .row{display:grid;grid-template-columns:84px 1fr 52px;gap:.5rem;align-items:center;margin:.3rem 0;}
  .row label{font-size:.62rem;color:var(--muted);letter-spacing:.04em;}
  .row input[type=range]{width:100%;accent-color:var(--phos);}
  .row .val{font-size:.64rem;color:var(--ink2);text-align:right;font-variant-numeric:tabular-nums;}
  .empty{color:var(--faint);font-size:.72rem;font-style:italic;padding:.5rem 0;}
  /* monitor */
  .leds{display:grid;grid-template-columns:repeat(auto-fit,minmax(120px,1fr));gap:1px;background:var(--line);border:1px solid var(--line);margin-bottom:1rem;}
  .led{background:linear-gradient(180deg,var(--panel2),var(--panel));padding:.7rem .8rem;position:relative;overflow:hidden;}
  .led::after{content:"";position:absolute;left:0;top:0;bottom:0;width:2px;background:var(--c,var(--phos));box-shadow:0 0 10px var(--c,var(--phos));}
  .led .k{font-size:.56rem;letter-spacing:.16em;color:var(--muted);text-transform:uppercase;}
  .led .v{font-size:1.5rem;font-weight:700;color:var(--ink2);font-variant-numeric:tabular-nums;line-height:1.2;}
  .led .v small{font-size:.7rem;color:var(--muted);font-weight:400;}
  .led .v .n{color:var(--c,var(--phos));text-shadow:0 0 12px var(--c,var(--phos));}
  /* A/V skew gauge */
  .gauge{border:1px solid var(--line);background:var(--panel);padding:.8rem .95rem;margin-bottom:1rem;}
  .gauge .gh{display:flex;justify-content:space-between;font-size:.6rem;letter-spacing:.16em;text-transform:uppercase;color:var(--muted);margin-bottom:.5rem;}
  .gauge .gh b{color:var(--c,var(--phos));font-size:.72rem;}
  .track{position:relative;height:14px;background:linear-gradient(90deg,rgba(47,224,138,.25) 0 26%,rgba(241,165,47,.25) 26% 60%,rgba(255,79,87,.25) 60%);border:1px solid var(--line);}
  .track .needle{position:absolute;top:-3px;bottom:-3px;width:2px;background:var(--ink2);box-shadow:0 0 8px var(--ink2);transition:left .35s ease;}
  .track .ticks{position:absolute;inset:0;font-size:.5rem;color:var(--faint);}
  .gscale{display:flex;justify-content:space-between;font-size:.52rem;color:var(--faint);margin-top:.25rem;letter-spacing:.06em;}
  canvas{width:100%;height:200px;border:1px solid var(--line);background:
    linear-gradient(var(--line) 1px,transparent 1px) 0 0/100% 25%,var(--panel);display:block;}
  .chl{display:flex;gap:1.2rem;font-size:.6rem;color:var(--muted);margin-top:.5rem;letter-spacing:.06em;}
  .chl b{font-weight:700;} .chl .g{color:var(--phos);} .chl .a{color:var(--amber);}
  .snap{margin-top:1rem;}
  .snap button{font-family:var(--mono);font-size:.66rem;letter-spacing:.06em;color:var(--ink);background:var(--panel);border:1px solid var(--line);padding:.45rem .7rem;cursor:pointer;margin-right:.4rem;}
  .snap button:hover{border-color:var(--cyan);color:var(--cyan);}
  textarea{width:100%;height:120px;margin-top:.6rem;background:#05070a;border:1px solid var(--line);color:var(--ink);font-family:var(--mono);font-size:.66rem;padding:.6rem;resize:vertical;}
</style>
</head>
<body>
<div class="wrap">
  <header>
    <div>
      <div class="kick">Impair · Transit-WPT</div>
      <h1>MoQ <b>LIVE</b> CONTROL</h1>
      <div class="sub">Prism glass-to-glass · downlink toxics · live QoE</div>
    </div>
    <div class="warn">Real Prism MoQ through a swappable-engine relay. A live-mutated run is NOT bit-deterministic — Snapshot crystallizes the stack into a replayable S2C scenario.</div>
  </header>

  <div class="grid">
    <section class="pane">
      <div class="ph">Downlink toxics — server ▸ subscriber</div>
      <div class="pb">
        <div class="palette" id="palette"></div>
        <div id="stack"></div>
        <div class="snap">
          <button onclick="snap()">Snapshot ▸ scenario</button>
          <button onclick="copySnap()">Copy</button>
          <button onclick="dlSnap()">Download</button>
          <textarea id="snapText" readonly placeholder="POST /api/snapshot → committable S2C scenario JSON"></textarea>
        </div>
      </div>
    </section>

    <section class="pane">
      <div class="ph">Glass-to-glass monitor</div>
      <div class="pb">
        <div class="leds" id="leds"></div>
        <div class="gauge">
          <div class="gh"><span>A / V SYNC SKEW</span><b id="skewLabel">—</b></div>
          <div class="track"><div class="needle" id="needle" style="left:0%"></div></div>
          <div class="gscale"><span>0</span><span>±400ms in-sync</span><span>±1.5s drift</span><span>≥2.5s broken</span></div>
        </div>
        <canvas id="chart" width="800" height="200"></canvas>
        <div class="chl">
          <span class="g"><b>━</b> delivered % (video fps vs clean baseline)</span>
          <span class="a"><b>▮</b> A/V skew magnitude</span>
        </div>
      </div>
    </section>
  </div>
</div>

<script>
(function(){
  "use strict";
  var CELLS={
    loss:{nm:"Bernoulli loss",p:[{k:"p",l:"loss p",min:0,max:.3,step:.005}]},
    ge:{nm:"Gilbert-Elliott",p:[{k:"p",l:"p · G→B",min:0,max:.3,step:.005},{k:"r",l:"r · B→G",min:.05,max:1,step:.05}]},
    delay:{nm:"Delay + jitter",p:[{k:"baseMs",l:"base ms",min:0,max:300,step:5},{k:"jitterMs",l:"jitter ms",min:0,max:120,step:5}]},
    reorder:{nm:"Reorder",p:[{k:"reorderPct",l:"reorder",min:0,max:.2,step:.005},{k:"gapMs",l:"gap ms",min:0,max:60,step:5},{k:"dupPct",l:"dup",min:0,max:.1,step:.005}]},
    corrupt:{nm:"Bit corrupt",p:[{k:"pct",l:"corrupt",min:0,max:.02,step:.0005}]},
    ratelimit:{nm:"Rate limit",p:[{k:"rateMbps",l:"Mbps",min:.5,max:20,step:.5},{k:"queueBytes",l:"queue B",min:8000,max:256000,step:8000}]}
  };
  var ORDER=["loss","ge","delay","reorder","corrupt","ratelimit"];
  function api(u,o){return fetch(u,o).then(function(r){return r.ok?(r.status===204?null:r.json()):Promise.reject(r);});}
  function el(t,c,h){var e=document.createElement(t);if(c)e.className=c;if(h!=null)e.innerHTML=h;return e;}

  // palette
  var pal=document.getElementById("palette");
  ORDER.forEach(function(k){var b=el("button",null,CELLS[k].nm);b.onclick=function(){api("/api/toxics",{method:"POST",body:JSON.stringify({kind:k})}).then(loadStack);};pal.appendChild(b);});

  // stack
  var debounce={};
  function loadStack(){ api("/api/toxics").then(renderStack); }
  function renderStack(list){
    var host=document.getElementById("stack"); host.innerHTML="";
    if(!list.length){ host.appendChild(el("div","empty","No toxics — the link is clean. Add a cell to impair the downlink.")); return; }
    list.forEach(function(t){
      var def=CELLS[t.kind]||{nm:t.kind,p:[]};
      var box=el("div","tox");
      box.appendChild(el("div","th",'<span class="nm">'+def.nm+'</span><span class="id">'+t.id+'</span><button title="remove">✕</button>'));
      box.querySelector("button").onclick=function(){api("/api/toxics/"+t.id,{method:"DELETE"}).then(loadStack);};
      var tp=el("div","tp");
      def.p.forEach(function(pp){
        var v=t.params[pp.k]; if(v==null)v=pp.min;
        var row=el("div","row");
        row.innerHTML='<label>'+pp.l+'</label><input type="range" min="'+pp.min+'" max="'+pp.max+'" step="'+pp.step+'" value="'+v+'"><span class="val" id="v_'+t.id+'_'+pp.k+'">'+fmtv(v)+'</span>';
        var inp=row.querySelector("input");
        inp.oninput=function(){
          document.getElementById("v_"+t.id+"_"+pp.k).textContent=fmtv(parseFloat(inp.value));
          clearTimeout(debounce[t.id+pp.k]);
          debounce[t.id+pp.k]=setTimeout(function(){
            var body={}; body[pp.k]=parseFloat(inp.value);
            api("/api/toxics/"+t.id,{method:"PATCH",body:JSON.stringify(body)});
          },90);
        };
        tp.appendChild(row);
      });
      box.appendChild(tp); host.appendChild(box);
    });
  }
  function fmtv(v){ return (Math.abs(v)<1&&v!==0)?v.toFixed(4).replace(/0+$/,"").replace(/\.$/,""):String(v); }

  // monitor
  var leds=document.getElementById("leds");
  function led(k,v,c){var e=el("div","led");if(c)e.style.setProperty("--c",c);e.innerHTML='<div class="k">'+k+'</div><div class="v">'+v+'</div>';leds.appendChild(e);}
  var cv=document.getElementById("chart"), ctx=cv.getContext("2d");
  function skewColor(ms){ms=Math.abs(ms);return ms<=400?"var(--phos)":ms<=1500?"var(--amber)":"var(--red)";}
  function deliveryColor(p){return p>=80?"var(--phos)":p>=40?"var(--amber)":"var(--red)";}

  function poll(){
    api("/api/stats").then(function(s){
      leds.innerHTML="";
      led("Delivered",'<span class="n">'+Math.round(s.deliveredPct)+'</span><small>%</small>',deliveryColor(s.deliveredPct));
      led("Video fps",'<span class="n">'+Math.round(s.fps)+'</span>',"var(--cyan)");
      led("Keyframe/s",'<span class="n">'+(s.keyframeFps||0).toFixed(1)+'</span>',"var(--cyan)");
      led("Bitrate",'<span class="n">'+(s.bitrateMbps||0).toFixed(1)+'</span><small> Mbps</small>',"var(--phos)");
      led("A/V skew",'<span class="n">'+(s.avValid?(s.avSkewMs/1000).toFixed(2)+'<small> s</small>':'—')+'</span>',skewColor(s.avSkewMs));
      led("Relay drops",'<span class="n">'+s.relayDropped+'</span>',s.relayDropped>0?"var(--red)":"var(--phos)");

      // skew gauge: map |skew| 0..2500ms onto 0..100%
      var mag=s.avValid?Math.min(2500,Math.abs(s.avSkewMs)):0;
      document.getElementById("needle").style.left=(mag/2500*100)+"%";
      document.getElementById("needle").style.background=s.avValid?"var(--ink2)":"var(--faint)";
      document.getElementById("skewLabel").textContent=s.avValid?((s.avSkewMs>=0?"+":"")+(s.avSkewMs/1000).toFixed(2)+" s "+(Math.abs(s.avSkewMs)<=400?"IN SYNC":Math.abs(s.avSkewMs)<=1500?"DRIFTING":"BROKEN")):"single track";
      document.getElementById("skewLabel").style.color=skewColor(s.avSkewMs);

      drawChart(s.series||[]);
    }).catch(function(){}).finally(function(){setTimeout(poll,600);});
  }
  function drawChart(series){
    var W=cv.width,H=cv.height; ctx.clearRect(0,0,W,H);
    if(!series.length)return;
    var n=series.length, step=W/Math.max(60,n);
    // amber skew bars (magnitude scaled 0..2500ms -> full height)
    ctx.fillStyle="rgba(241,165,47,.55)";
    series.forEach(function(p,i){
      var mag=p.avValid?Math.min(2500,Math.abs(p.avSkewMs)):0;
      var h=mag/2500*H; ctx.fillRect(i*step, H-h, Math.max(1,step-1), h);
    });
    // green delivered% line
    ctx.beginPath(); ctx.lineWidth=2; ctx.strokeStyle="#2fe08a"; ctx.shadowColor="#2fe08a"; ctx.shadowBlur=8;
    series.forEach(function(p,i){ var y=H-(Math.max(0,Math.min(100,p.deliveredPct))/100*H); if(i===0)ctx.moveTo(0,y); else ctx.lineTo(i*step,y); });
    ctx.stroke(); ctx.shadowBlur=0;
  }

  // snapshot
  window.snap=function(){ fetch("/api/snapshot",{method:"POST"}).then(function(r){return r.text();}).then(function(t){document.getElementById("snapText").value=t;}); };
  window.copySnap=function(){ var t=document.getElementById("snapText"); t.select(); document.execCommand("copy"); };
  window.dlSnap=function(){ var b=new Blob([document.getElementById("snapText").value],{type:"application/json"}); var a=document.createElement("a"); a.href=URL.createObjectURL(b); a.download="moq-live-snapshot.json"; a.click(); };

  loadStack(); poll();
})();
</script>
</body>
</html>
`
