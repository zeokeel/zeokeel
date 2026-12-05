# 列出“依赖都已移植”的未开始 DSH 包（名称 + 宿主 TS 行数）。
# 用法：DSH_SRC=<DSH v0.2.3-alpha.3 源码目录> python3 tools/ready.py
import json,os,glob,sys
DSH=os.environ.get('DSH_SRC','/root/.cache/zeokeel-scratch/src/dsh')
ZK=os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
pk={}
for pj in glob.glob(DSH+'/packages/*/*/package.json')+glob.glob(DSH+'/vendor/*/package.json'):
    d=os.path.dirname(pj); p=json.load(open(pj)); rel=os.path.relpath(d,DSH)
    deps=[k for k in {**p.get('dependencies',{}),**p.get('peerDependencies',{})} if k.startswith('@deepseek-ai/')]
    loc=sum(sum(1 for _ in open(f,errors='ignore')) for f in glob.glob(d+'/src/**/*.ts',recursive=True) if '.spec.' not in f)
    pk[p['name']]=(rel,deps,loc)
def zkdir(rel):
    if rel.startswith('vendor/'):
        n=rel.split('/')[1]; return {'cordis':None,'cordis-plugin-loader':'third_party/loader'}.get(n,'third_party/'+n)
    return rel
def done(name):
    rel=pk[name][0]
    if rel=='vendor/cordis': return True
    z=zkdir(rel)
    return z and os.path.exists(os.path.join(ZK,z,'PARITY.md'))
ready=[]
for n,(rel,deps,loc) in pk.items():
    if done(n) or rel.startswith(('packages/experimental','packages/bundle','packages/test','packages/dev')): continue
    missing=[d for d in deps if d in pk and not done(d)]
    if not missing: ready.append((rel,loc))
for r,l in sorted(ready): print(r,l)
