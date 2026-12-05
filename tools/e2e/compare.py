# 对比两份 dshrecord 轨迹里调用的接口与结果：python3 tools/e2e/compare.py <DSH 轨迹> <ZeoKeel 轨迹>
import json,sys,re
def calls(p):
    out={}
    for l in open(p):
        r=json.loads(l)
        if r['kind']=='http' and not re.match(r'^/(plugins|assets)/|.*\.(js|css|svg|png|woff2|webmanifest)(\?|$)',r['path']):
            k=r['method']+' '+r['path'].split('?')[0]
            res=r.get('resBody')
            ok=None
            if isinstance(res,dict) and 'result' in res: ok='ok' if res['result'].get('ok') else 'ERR:'+res['result'].get('error',{}).get('code','')
            out.setdefault(k,set()).add(f"{r['status']}{'/'+ok if ok else ''}")
        if r['kind']=='ws-frame' and r['dir']=='up' and isinstance(r.get('frame'),dict) and r['frame'].get('type')=='open':
            out.setdefault('MUX '+r['frame']['endpoint'],set()).add('open')
        if r['kind']=='ws-frame' and r['dir']=='down' and isinstance(r.get('frame'),dict) and r['frame'].get('type')=='error':
            out.setdefault('MUX-ERR '+r['frame'].get('error',{}).get('code',''),set()).add(r['frame'].get('error',{}).get('message','')[:60])
    return out
d=calls(sys.argv[1]); z=calls(sys.argv[2])
for k in sorted(set(d)|set(z)):
    a=','.join(sorted(d.get(k,[]))) or '-'; b=','.join(sorted(z.get(k,[]))) or '-'
    mark='  ' if a==b else '≠ '
    print(f"{mark}{k:55s} DSH={a:22s} ZK={b}")
