package preview

const shimMarker = "data-marotte-shim"

// Reading localStorage in a sandboxed frame without allow-same-origin throws a SecurityError, which
// breaks most demo pages on their first line.
const storageShim = `<script ` + shimMarker + `>(()=>{for(const n of["localStorage","sessionStorage"]){try{void window[n]}catch{const m=new Map,s={get length(){return m.size},key(i){return[...m.keys()][i]??null},getItem(k){k=String(k);return m.has(k)?m.get(k):null},setItem(k,v){m.set(String(k),String(v))},removeItem(k){m.delete(String(k))},clear(){m.clear()}};Object.defineProperty(window,n,{value:s,configurable:true})}}})();</script>`

// linkShim opens a link that leaves the page's folder in a browser tab of its own: the preview frame shows no other
// site, and the page itself stays. Listening on the window runs it last, after the page's own handlers.
const linkShim = `<script ` + shimMarker + `>addEventListener("click",e=>{const a=e.composedPath().find(n=>n instanceof HTMLAnchorElement);if(!a||a.target||a.hasAttribute("download")||!/^https?:$/.test(a.protocol))return;const own=location.origin+location.pathname.match(/^\/preview\/(?:tab\/)?[^/]+\//)?.[0];if(!a.href.startsWith(own))a.target="_blank"});</script>`
