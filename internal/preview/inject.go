package preview

const shimMarker = "data-marotte-shim"

// Reading localStorage in a sandboxed frame without allow-same-origin throws a SecurityError, which
// breaks most demo pages on their first line.
const storageShim = `<script ` + shimMarker + `>(()=>{for(const n of["localStorage","sessionStorage"]){try{void window[n]}catch{const m=new Map,s={get length(){return m.size},key(i){return[...m.keys()][i]??null},getItem(k){k=String(k);return m.has(k)?m.get(k):null},setItem(k,v){m.set(String(k),String(v))},removeItem(k){m.delete(String(k))},clear(){m.clear()}};Object.defineProperty(window,n,{value:s,configurable:true})}}})();</script>`

// linkShim opens a link that leads out of the page's folder in a browser tab of its own, unless the page handles the
// click itself: the preview frame shows nothing else, and the tab route's page would be gone. It takes open and URL
// before the page's scripts run, which often have an "open" of their own.
const linkShim = `<script ` + shimMarker + `>((open,URL)=>addEventListener("click",e=>{if(e.defaultPrevented||e.button||e.ctrlKey||e.metaKey||e.shiftKey||e.altKey)return;const a=e.composedPath().find(n=>/^a(rea)?$/.test(n.localName)&&n.href);if(!a||a.hasAttribute("download"))return;const u=new URL(a.href.baseVal??a.href,document.baseURI),own=location.origin+location.pathname.match(/^\/preview\/(?:tab\/)?[^/]+\//)?.[0];if(!/^https?:$/.test(u.protocol)||u.href.startsWith(own))return;e.preventDefault();open(u,"_blank","noopener")}))(open,URL);</script>`
