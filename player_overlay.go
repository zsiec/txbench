package main

// playerOverlay is injected into Prism's player page: a floating impairment
// console (drag loss/delay up and the WebCodecs frames freeze/tear live) plus a
// FATE STRIP pinned under the video that scrolls the real-time outcome of every
// interval — packets dropped by the impairment, and which the transport clawed
// back via ARQ retransmission or FEC. The strip makes the defense visible: crank
// loss and watch blue/purple recovery marks chase the red, until they can't.
const playerOverlay = `
<style>
  #tw-impair{position:fixed;top:14px;right:14px;z-index:99999;width:304px;
    font-family:ui-monospace,"SF Mono",Menlo,monospace;font-size:12px;color:#c6d6cb;
    background:rgba(8,11,14,.93);border:1px solid #1f9a60;box-shadow:0 0 28px -8px #2fe08a;backdrop-filter:blur(3px);}
  #tw-impair .h{display:flex;justify-content:space-between;align-items:center;padding:.5rem .65rem;border-bottom:1px solid #1a232c;
    background:repeating-linear-gradient(135deg,rgba(47,224,138,.06) 0 8px,transparent 8px 16px);}
  #tw-impair .h b{color:#2fe08a;letter-spacing:.18em;font-size:.62rem;text-transform:uppercase;}
  #tw-impair .h .x{cursor:pointer;color:#5f7268;}
  #tw-impair .b{padding:.6rem .65rem;max-height:70vh;overflow:auto;}
  #tw-impair .pal{display:flex;flex-wrap:wrap;gap:.3rem;margin-bottom:.55rem;}
  #tw-impair .pal button{font:inherit;font-size:.6rem;text-transform:uppercase;letter-spacing:.04em;color:#c6d6cb;
    background:#0c1014;border:1px solid #1a232c;padding:.3rem .45rem;cursor:pointer;}
  #tw-impair .pal button:hover{border-color:#1f9a60;color:#2fe08a;}
  #tw-impair .tox{border:1px solid #1a232c;margin-bottom:.45rem;background:#0c1014;}
  #tw-impair .tox .th{display:flex;justify-content:space-between;padding:.32rem .5rem;border-bottom:1px solid #1a232c;}
  #tw-impair .tox .th .nm{color:#e9f2ec;font-size:.66rem;text-transform:uppercase;letter-spacing:.08em;}
  #tw-impair .tox .th .rm{cursor:pointer;color:#ff4f57;border:none;background:none;font-size:.7rem;}
  #tw-impair .p{margin:.5rem .55rem;}
  #tw-impair .p .pt{display:flex;justify-content:space-between;align-items:baseline;margin-bottom:.16rem;}
  #tw-impair .p .pt .pl{font-size:.56rem;color:#7f9387;text-transform:uppercase;letter-spacing:.1em;}
  #tw-impair .p .pt .pv{font-size:.92rem;font-weight:600;color:#e9f2ec;font-variant-numeric:tabular-nums;}
  #tw-impair .p input[type=range]{width:100%;margin:0;height:14px;accent-color:#2fe08a;cursor:pointer;display:block;}
  #tw-impair .p .meter{height:4px;background:#10171b;margin-top:.16rem;overflow:hidden;}
  #tw-impair .p .meter i{display:block;height:100%;transition:width .06s linear;}
  #tw-impair .empty{color:#37463e;font-size:.62rem;font-style:italic;padding:.3rem 0;}
  #tw-impair .st{font-size:.58rem;color:#5f7268;margin-top:.4rem;letter-spacing:.05em;}
  #tw-impair .st b{color:#ff4f57;}
  #tw-impair.min .b{display:none;}

  #tw-fate{position:fixed;left:0;right:0;bottom:0;z-index:99998;pointer-events:none;
    font-family:ui-monospace,"SF Mono",Menlo,monospace;color:#c6d6cb;
    background:linear-gradient(to top,rgba(6,9,11,.95),rgba(6,9,11,.78) 60%,rgba(6,9,11,0));padding:6px 12px 8px;}
  #tw-fate .fl{display:flex;align-items:center;gap:1rem;font-size:.58rem;letter-spacing:.06em;margin-bottom:4px;}
  #tw-fate .ft{color:#2fe08a;text-transform:uppercase;letter-spacing:.18em;font-weight:600;}
  #tw-fate .leg{display:flex;gap:.85rem;color:#7f9387;}
  #tw-fate .leg span{display:inline-flex;align-items:center;gap:.3rem;}
  #tw-fate .leg i{width:9px;height:9px;border-radius:1px;display:inline-block;}
  #tw-fate .ftot{margin-left:auto;color:#7f9387;font-variant-numeric:tabular-nums;}
  #tw-fate .fnote{color:#5f7268;font-style:italic;}
  #tw-fate canvas{display:block;width:100%;height:54px;}
</style>
<div id="tw-impair">
  <div class="h"><b>◉ Impair · __LEG__</b><span class="x" onclick="document.getElementById('tw-impair').classList.toggle('min')">▣</span></div>
  <div class="b">
    <div class="pal" id="twpal"></div>
    <div id="twstack"></div>
    <div class="st" id="twst">relay clean · add a cell and drag loss up to break the picture</div>
  </div>
</div>
<div id="tw-fate">
  <div class="fl">
    <span class="ft">◉ Fate strip</span>
    <span class="leg">
      <span><i style="background:#2fe08a"></i>delivered</span>
      <span><i style="background:#3da5ff"></i>ARQ recovered</span>
      <span><i style="background:#b07cff"></i>FEC recovered</span>
      <span><i style="background:#ff4f57"></i>lost</span>
      <span class="fnote" id="twfnote"></span>
    </span>
    <span class="ftot" id="twftot"></span>
  </div>
  <canvas id="twfc"></canvas>
</div>
<script>
(function(){
  // In COMPARE (bake-off) mode the per-player impair panel is hidden — one shared
  // control in the console drives every subject — but the fate strip + HUD stay.
  var SLAVE = /[?&]compare=1/.test(location.search);
  if (SLAVE) { var ip = document.getElementById("tw-impair"); if (ip) ip.style.display = "none"; }
  // toxic cells: each param carries a display format + a hue for its fill meter.
  var CELLS={
    loss:{nm:"loss",p:[{k:"p",l:"loss",min:0,max:1,step:.01,f:"pct",c:"#ff4f57"}]},
    ge:{nm:"GE burst",p:[{k:"p",l:"→ bad",min:0,max:.5,step:.01,f:"pct",c:"#ff8a3d"},{k:"r",l:"→ good",min:.05,max:1,step:.05,f:"x",c:"#2fe08a"}]},
    delay:{nm:"delay",p:[{k:"baseMs",l:"base",min:0,max:500,step:5,f:"ms",c:"#3da5ff"},{k:"jitterMs",l:"jitter",min:0,max:200,step:5,f:"ms",c:"#3da5ff"}]},
    reorder:{nm:"reorder",p:[{k:"reorderPct",l:"reorder",min:0,max:.3,step:.01,f:"pct",c:"#b07cff"},{k:"gapMs",l:"gap",min:0,max:80,step:5,f:"ms",c:"#b07cff"}]},
    corrupt:{nm:"corrupt",p:[{k:"pct",l:"corrupt",min:0,max:.05,step:.001,f:"pct",c:"#ffd23d"}]},
    ratelimit:{nm:"ratelimit",p:[{k:"rateMbps",l:"rate",min:.5,max:20,step:.5,f:"mbps",c:"#2fe08a"}]}
  };
  var ORDER=["loss","ge","delay","reorder","corrupt","ratelimit"],dbc={};
  function api(u,o){return fetch(u,o).then(function(r){return r.ok?(r.status===204?null:r.json()):Promise.reject(r);});}
  function fmtv(pp,v){
    if(pp.f==="pct"){var p=v*100;return (p>0&&p<10?p.toFixed(1):Math.round(p))+"%";}
    if(pp.f==="ms")return Math.round(v)+" ms";
    if(pp.f==="mbps")return v+" Mbps";
    if(pp.f==="x")return (+v).toFixed(2)+"×";
    return String(v);
  }
  function fillW(pp,v){return Math.round((v-pp.min)/(pp.max-pp.min)*100)+"%";}

  var pal=document.getElementById("twpal");
  ORDER.forEach(function(k){var b=document.createElement("button");b.textContent=CELLS[k].nm;
    b.onclick=function(){api("/impair/toxics",{method:"POST",body:JSON.stringify({kind:k})}).then(load);};pal.appendChild(b);});
  function load(){api("/impair/toxics").then(render);}
  function render(list){var h=document.getElementById("twstack");h.innerHTML="";
    if(!list.length){h.innerHTML='<div class="empty">no toxics — link is clean</div>';return;}
    list.forEach(function(t){var d=CELLS[t.kind]||{nm:t.kind,p:[]};var box=document.createElement("div");box.className="tox";
      box.innerHTML='<div class="th"><span class="nm">'+d.nm+'</span><button class="rm" title="remove">✕</button></div>';
      box.querySelector(".rm").onclick=function(){api("/impair/toxics/"+t.id,{method:"DELETE"}).then(load);};
      d.p.forEach(function(pp){var v=t.params[pp.k];if(v==null)v=pp.min;
        var p=document.createElement("div");p.className="p";
        p.innerHTML='<div class="pt"><span class="pl">'+pp.l+'</span><span class="pv" id="pv_'+t.id+pp.k+'">'+fmtv(pp,v)+'</span></div>'+
          '<input type=range min="'+pp.min+'" max="'+pp.max+'" step="'+pp.step+'" value="'+v+'">'+
          '<div class="meter"><i id="pm_'+t.id+pp.k+'" style="width:'+fillW(pp,v)+';background:'+pp.c+'"></i></div>';
        var inp=p.querySelector("input");
        inp.oninput=function(){var nv=+inp.value;
          document.getElementById("pv_"+t.id+pp.k).textContent=fmtv(pp,nv);
          document.getElementById("pm_"+t.id+pp.k).style.width=fillW(pp,nv);
          clearTimeout(dbc[t.id+pp.k]);dbc[t.id+pp.k]=setTimeout(function(){var b={};b[pp.k]=nv;
            api("/impair/toxics/"+t.id,{method:"PATCH",body:JSON.stringify(b)});},80);};
        box.appendChild(p);});
      h.appendChild(box);});}

  // ── fate strip: diff /impair/stats every 300ms into a scrolling timeline.
  var fc=document.getElementById("twfc"),fctx=fc.getContext("2d");
  function fcsize(){fc.width=fc.clientWidth;fc.height=54;}
  fcsize();addEventListener("resize",fcsize);
  var fcols=[],fprev=null,ftot={arq:0,fec:0,lost:0},COLW=3;
  function drawFate(){
    var W=fc.width,H=fc.height;fctx.clearRect(0,0,W,H);
    var emax=8;fcols.forEach(function(c){var s=c.arq+c.fec+c.lost;if(s>emax)emax=s;});
    var x=W-fcols.length*COLW;
    fcols.forEach(function(c){
      fctx.fillStyle=c.live?"rgba(47,224,138,.5)":"rgba(95,114,104,.28)";
      fctx.fillRect(x,H-2,COLW-0.5,2); // baseline: stream alive
      var y=H-2;
      function seg(n,col){if(n<=0)return;var hh=Math.max(1.5,n/emax*(H-5));y-=hh;fctx.fillStyle=col;fctx.fillRect(x,y,COLW-0.5,hh);}
      seg(c.lost,"#ff4f57");seg(c.arq,"#3da5ff");seg(c.fec,"#b07cff"); // lost at bottom, then ARQ, then FEC
      x+=COLW;
    });
  }
  function poll(){api("/impair/stats").then(function(s){
    var rec=(s.arq!=null);
    document.getElementById("twst").innerHTML=s.toxics+" toxic(s) · relay fwd "+s.relayForwarded+" · <b>drops "+s.relayDropped+"</b>";
    document.getElementById("twfnote").textContent=rec?"":"· induced loss only (ARQ/FEC need gosrt · srtgo · ristgo)";
    var cur={arq:+s.arq||0,fec:+s.fec||0,lost:+s.lost||0,fwd:+s.relayForwarded||0,drop:+s.relayDropped||0,rec:rec};
    if(fprev){
      var col=rec
        ?{arq:Math.max(0,cur.arq-fprev.arq),fec:Math.max(0,cur.fec-fprev.fec),lost:Math.max(0,cur.lost-fprev.lost),live:cur.fwd>fprev.fwd}
        :{arq:0,fec:0,lost:Math.max(0,cur.drop-fprev.drop),live:cur.fwd>fprev.fwd};
      ftot.arq+=col.arq;ftot.fec+=col.fec;ftot.lost+=col.lost;
      fcols.push(col);
      var cap=Math.ceil(fc.width/COLW)+2;while(fcols.length>cap)fcols.shift();
      drawFate();
      document.getElementById("twftot").innerHTML=
        "ARQ <b style='color:#3da5ff'>"+ftot.arq+"</b> · FEC <b style='color:#b07cff'>"+ftot.fec+"</b> · lost <b style='color:#ff4f57'>"+ftot.lost+"</b>";
    }
    fprev=cur;
  }).catch(function(){}).finally(function(){setTimeout(poll,300);});}
  if(!SLAVE)load();poll();
})();
</script>
`
