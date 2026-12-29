// Liquid Glass theme: one-click Dark / Light toggle with rotate animation
(function(){var labels={light:'☀',dark:'🌙'};
var mq=matchMedia('(prefers-color-scheme: light)');
var saved='dark';try{saved=localStorage.getItem('orbital-theme')||'dark';}catch(e){}
if(saved!=='light'&&saved!=='dark')saved=(saved==='auto'&&mq.matches)?'light':'dark';
function apply(){var resolved=saved;
document.documentElement.setAttribute('data-theme',resolved);
var b=document.getElementById('themeBtn');if(b){b.textContent=labels[saved];b.title='Theme: '+saved;b.setAttribute('aria-label','Theme: '+saved+'. Activate to change.');}}
var header=document.querySelector('.site-header');
if(header){var btn=document.createElement('button');btn.id='themeBtn';btn.className='theme-btn';
btn.setAttribute('aria-label','Theme: dark or light');btn.textContent=labels[saved];
btn.addEventListener('click',function(){btn.classList.remove('spin');void btn.offsetWidth;btn.classList.add('spin');saved=(saved==='dark'?'light':'dark');
try{localStorage.setItem('orbital-theme',saved);}catch(e){}apply();});
header.appendChild(btn);}
if(mq.addEventListener)mq.addEventListener('change',apply);
apply();})();
// Mobile menu
var menuBtn=document.getElementById('menuBtn'),mainNav=document.getElementById('mainNav');
if(menuBtn&&mainNav){function closeMenu(){mainNav.classList.remove('open');document.body.classList.remove('menu-open');menuBtn.setAttribute('aria-expanded','false');}
menuBtn.addEventListener('click',function(e){e.stopPropagation();var opening=!mainNav.classList.contains('open');var kf=[{transform:'scale(.06)',transformOrigin:'calc(100% - 28px) -14px',opacity:0,borderRadius:'50% 10px 50% 50%'},{transform:'scale(1)',transformOrigin:'calc(100% - 28px) -14px',opacity:1,borderRadius:'24px'}];var opt={duration:1100,easing:'cubic-bezier(.45,.05,.25,1)',fill:'both'};if(opening){mainNav.classList.add('open');document.body.classList.add('menu-open');menuBtn.setAttribute('aria-expanded','true');if(mainNav.animate)mainNav.animate(kf,opt);}else{if(mainNav.animate){var a=mainNav.animate(kf.slice().reverse(),opt);a.onfinish=closeMenu;}else closeMenu();}});
document.addEventListener('click',function(e){if(mainNav.classList.contains('open')&&!mainNav.contains(e.target))closeMenu();});
document.addEventListener('keydown',function(e){if(e.key==='Escape'&&mainNav.classList.contains('open')){closeMenu();menuBtn.focus();}});mainNav.querySelectorAll('a').forEach(function(a){a.addEventListener('click',closeMenu);});}
// Download panel: hidden until click, animated options, Esc/outside closes
document.querySelectorAll('.dl-wrap').forEach(function(wrap){
  var btn=wrap.querySelector('.dl-toggle'),panel=wrap.querySelector('.dl-panel');if(!btn||!panel)return;
  function close(){panel.hidden=true;panel.setAttribute('aria-hidden','true');btn.setAttribute('aria-expanded','false');}
  btn.addEventListener('click',function(e){e.stopPropagation();
    if(panel.hidden){panel.hidden=false;panel.setAttribute('aria-hidden','false');btn.setAttribute('aria-expanded','true');}
    else close();});
  document.addEventListener('click',function(e){if(!panel.hidden&&!wrap.contains(e.target))close();});
  document.addEventListener('keydown',function(e){if(e.key==='Escape'&&!panel.hidden){close();btn.focus();}});
});
// Scroll reveal (fallback: everything visible if observer unsupported)
var reveals=document.querySelectorAll('.reveal');
if('IntersectionObserver' in window){var io=new IntersectionObserver(function(es){es.forEach(function(en){if(en.isIntersecting){en.target.classList.add('in');io.unobserve(en.target);}});},{threshold:.12});
reveals.forEach(function(el){io.observe(el);});}else{reveals.forEach(function(el){el.classList.add('in');});}
// Static/cache fallback: never leave reveal/download dependent on observer timing
setTimeout(function(){document.querySelectorAll('.reveal').forEach(function(el){el.classList.add('in');});},350);
// Orb expressions: cute -> joy -> listening -> thinking -> speaking -> sleepy -> success, click to change
(function(){var stage=document.querySelector('.orb-stage[data-expr]');if(!stage)return;
var exprs=['cute','joy','listening','thinking','speaking','sleepy','success'],i=0,timer=null,visible=true;
var reduced=matchMedia('(prefers-reduced-motion: reduce)').matches;
function show(n){i=(n+exprs.length)%exprs.length;stage.setAttribute('data-expr',exprs[i]);
stage.setAttribute('aria-label','Orbital orb, '+exprs[i]+' expression. Activate to change expression');}
function start(){if(reduced||timer||!visible)return;timer=setInterval(function(){show(i+1);},3400);}
function stop(){if(timer){clearInterval(timer);timer=null;}}
stage.addEventListener('click',function(){show(i+1);stop();start();});
stage.addEventListener('keydown',function(e){if(e.key==='Enter'||e.key===' '){e.preventDefault();show(i+1);}});
stage.addEventListener('mouseenter',stop);stage.addEventListener('mouseleave',start);
stage.addEventListener('focus',stop);stage.addEventListener('blur',start);
if('IntersectionObserver' in window){new IntersectionObserver(function(en){visible=en[0].isIntersecting;if(visible)start();else stop();}).observe(stage);}
document.addEventListener('visibilitychange',function(){if(document.hidden)stop();else start();});
start();})();

requestAnimationFrame(function(){requestAnimationFrame(function(){document.documentElement.classList.add('anim-ready');});});
// Header hide on scroll down (slow scroll too), show on scroll up
(function(){var header=document.querySelector('.site-header');if(!header)return;
if(matchMedia('(prefers-reduced-motion: reduce)').matches)return;
var anchor=window.scrollY,tick=false;
window.addEventListener('scroll',function(){if(tick)return;tick=true;requestAnimationFrame(function(){
var y=window.scrollY,d=y-anchor;
if(document.body.classList.contains('menu-open')){header.classList.remove('header-hide');anchor=y;}
else if(y<=80){header.classList.remove('header-hide');anchor=y;}
else if(d>24){header.classList.add('header-hide');anchor=y;}
else if(d<-24){header.classList.remove('header-hide');anchor=y;}
tick=false;});},{passive:true});})();

// Smooth FAQ details open/close (audit fix)
document.querySelectorAll('details.faq').forEach(function(d){
  var sum=d.querySelector('summary'); if(!sum||!d.animate) return;
  sum.addEventListener('click',function(e){
    e.preventDefault();
    var start=d.offsetHeight;
    if(!d.open){
      d.open=true;
      var end=d.offsetHeight;
      d.animate([{height:start+'px',opacity:.6},{height:end+'px',opacity:1}],{duration:650,easing:'cubic-bezier(.45,.05,.25,1)'});
    }else{
      var a=d.animate([{height:start+'px',opacity:1},{height:sum.offsetHeight+28+'px',opacity:.6}],{duration:550,easing:'cubic-bezier(.45,.05,.25,1)',fill:'both'});
      a.onfinish=function(){d.open=false;a.cancel();};
    }
  });
});
