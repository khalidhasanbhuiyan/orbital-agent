// Liquid Glass theme: Auto (system) / Light / Dark, like the Orbital app
(function(){var modes=['dark','light','auto'],labels={auto:'◐',light:'☀',dark:'🌙'};
var saved='dark';try{saved=localStorage.getItem('orbital-theme')||'dark';}catch(e){}
if(modes.indexOf(saved)<0)saved='dark';
var mq=matchMedia('(prefers-color-scheme: light)');
function apply(){var resolved=saved==='auto'?(mq.matches?'light':'dark'):saved;
document.documentElement.setAttribute('data-theme',resolved);
var b=document.getElementById('themeBtn');if(b)b.textContent=labels[saved];}
var header=document.querySelector('.site-header');
if(header){var btn=document.createElement('button');btn.id='themeBtn';btn.className='theme-btn';
btn.setAttribute('aria-label','Theme: auto, light or dark');btn.textContent=labels[saved];
btn.addEventListener('click',function(){saved=modes[(modes.indexOf(saved)+1)%3];
try{localStorage.setItem('orbital-theme',saved);}catch(e){}apply();});
header.appendChild(btn);}
if(mq.addEventListener)mq.addEventListener('change',apply);
apply();})();
// Mobile menu
var menuBtn=document.getElementById('menuBtn'),mainNav=document.getElementById('mainNav');
if(menuBtn){menuBtn.addEventListener('click',function(){var o=mainNav.classList.toggle('open');menuBtn.setAttribute('aria-expanded',o);});}
// Download panel: hidden until click, animated options, Esc/outside closes
document.querySelectorAll('.dl-wrap').forEach(function(wrap){
  var btn=wrap.querySelector('.dl-toggle'),panel=wrap.querySelector('.dl-panel');
  function close(){panel.hidden=true;panel.setAttribute('aria-hidden','true');btn.setAttribute('aria-expanded','false');}
  btn.addEventListener('click',function(e){e.stopPropagation();
    if(panel.hidden){panel.hidden=false;panel.setAttribute('aria-hidden','false');btn.setAttribute('aria-expanded','true');}
    else close();});
  document.addEventListener('click',function(e){if(!panel.hidden&&!wrap.contains(e.target))close();});
  document.addEventListener('keydown',function(e){if(e.key==='Escape'&&!panel.hidden)close();});
});
// Scroll reveal (fallback: everything visible if observer unsupported)
var reveals=document.querySelectorAll('.reveal');
if('IntersectionObserver' in window){var io=new IntersectionObserver(function(es){es.forEach(function(en){if(en.isIntersecting){en.target.classList.add('in');io.unobserve(en.target);}});},{threshold:.12});
reveals.forEach(function(el){io.observe(el);});}else{reveals.forEach(function(el){el.classList.add('in');});}
// Animated counters
document.querySelectorAll('.count').forEach(function(el){
  var target=+el.dataset.count,start=null;
  function step(ts){if(!start)start=ts;var p=Math.min((ts-start)/1600,1);
    el.textContent=Math.floor(target*(1-Math.pow(1-p,3))).toLocaleString('en-US');
    if(p<1)requestAnimationFrame(step);}requestAnimationFrame(step);});
// Twinkling stars
var cv=document.getElementById('stars');
if(cv&&!window.matchMedia('(prefers-reduced-motion: reduce)').matches){
  var ctx=cv.getContext('2d'),stars=[];
  function size(){cv.width=innerWidth;cv.height=innerHeight;
    stars=Array.from({length:innerWidth<760?24:48},function(){return{x:Math.random()*cv.width,y:Math.random()*cv.height,r:Math.random()*1.9+.4,p:Math.random()*6.28,vx:(Math.random()-.5)*.16,vy:-(.06+Math.random()*.28),ox:0,oy:0};});}
  size();addEventListener('resize',size);
  var mx=-999,my=-999;
  addEventListener('pointermove',function(e){mx=e.clientX;my=e.clientY;},{passive:true});
  (function draw(t){if(document.hidden){requestAnimationFrame(draw);return;}ctx.clearRect(0,0,cv.width,cv.height);
    stars.forEach(function(s){s.x+=s.vx+Math.sin(t/1600+s.p)*.08;s.y+=s.vy;
      if(s.y<-4){s.y=cv.height+4;s.x=Math.random()*cv.width;}
      if(s.x<-4)s.x=cv.width+4;if(s.x>cv.width+4)s.x=-4;
      var dx=s.x-mx,dy=s.y-my,d2=dx*dx+dy*dy;
      if(d2<19600){var d=Math.sqrt(d2)||1,f=(140-d)/140*1.6;s.ox+=dx/d*f;s.oy+=dy/d*f;}
      s.ox*=.92;s.oy*=.92;
      ctx.globalAlpha=.35+.55*Math.abs(Math.sin(t/900+s.p));
      ctx.fillStyle='#bff5ec';ctx.beginPath();ctx.arc(s.x+s.ox,s.y+s.oy,s.r,0,6.28);ctx.fill();});
    requestAnimationFrame(draw);})(0);}
// Static/cache fallback: never leave reveal/download dependent on observer timing
setTimeout(function(){document.querySelectorAll('.reveal').forEach(function(el){el.classList.add('in');});},350);
