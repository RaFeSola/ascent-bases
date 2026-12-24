import os,json,time,hashlib,hmac,gzip,zlib,threading,uuid,re,secrets
from fastapi import FastAPI,Request,HTTPException,Header,Body
from fastapi.responses import StreamingResponse,FileResponse
D='/data';B=D+'/bases';V=D+'/versoes';C=D+'/conflitos';U=D+'/envios'
for p in (B,V,C,U,D+'/atualizacao'):os.makedirs(p,exist_ok=True)
KEEP=int(os.environ.get('KEEP','10'));SETUP=os.environ.get('SETUP_CODE','');UPKEY=os.environ.get('UPDATE_KEY','');A=D+'/atualizacao'
L=threading.Lock();app=FastAPI()
def agora():return time.strftime('%Y-%m-%d %H:%M:%S')
def ld(n):
 try:return json.load(open(D+'/'+n+'.json',encoding='utf-8'))
 except Exception:return {}
def sv(n,s):
 f=D+'/'+n+'.json';open(f+'.tmp','w',encoding='utf-8').write(json.dumps(s,indent=1,ensure_ascii=False));os.replace(f+'.tmp',f)
def log(u,a,b,**k):
 with open(D+'/log.jsonl','a',encoding='utf-8') as f:f.write(json.dumps(dict(data=agora(),tecnico=u['nome'],login=u['login'],acao=a,base=b,**k),ensure_ascii=False)+'\n')
def hs(senha,sal):return hashlib.pbkdf2_hmac('sha256',senha.encode(),bytes.fromhex(sal),200000).hex()
def checa_senha(s):
 if len(s or '')<6:raise HTTPException(400,'a senha precisa ter pelo menos 6 caracteres')
def user(login):
 u=ld('usuarios').get(login)
 return dict(u,login=login) if u else None
def sessao(t,livre_troca=False):
 lg=ld('sessoes').get((t or '').replace('Bearer ',''),{}).get('login')
 u=user(lg) if lg else None
 if not u or not u.get('ativo',True):raise HTTPException(401,'faca login')
 if u.get('trocar') and not livre_troca:raise HTTPException(403,'troque a senha')
 return u
def admin(t):
 u=sessao(t)
 if not u.get('admin'):raise HTTPException(403,'so o administrador')
 return u
def nova_sessao(lg):
 t=secrets.token_urlsafe(32)
 with L:s=ld('sessoes');s[t]={'login':lg,'criado':agora()};sv('sessoes',s)
 return t
def pub(u):return {k:u.get(k) for k in ('login','nome','admin','ativo','trocar')}
def nm(n):
 if not re.fullmatch(r'[\w .()-]+\.fdb',n,re.I):raise HTTPException(400,'nome invalido')
 return n
def livre(e,u):e['com']=[c for c in e.get('com') or [] if isinstance(c,dict) and c.get('login')!=u['login']]
def pegar(n,u):
 with L:
  s=ld('estado');e=s.setdefault(n,{});livre(e,u);e['com'].append({'tecnico':u['nome'],'login':u['login'],'desde':agora()});sv('estado',s)
 return e
@app.get('/api/setup')
def setup_info():return {'precisa':not ld('usuarios')}
@app.post('/api/setup')
def setup(d:dict=Body(...)):
 lg=str(d.get('usuario','')).strip().lower()
 with L:
  if ld('usuarios'):raise HTTPException(409,'o administrador ja foi criado')
  if not SETUP or not hmac.compare_digest(str(d.get('codigo','')),SETUP):time.sleep(2);raise HTTPException(403,'codigo de ativacao invalido')
  if not re.fullmatch(r'[a-z0-9._-]{2,30}',lg):raise HTTPException(400,'usuario invalido (use letras, numeros, ponto ou traco)')
  checa_senha(d.get('senha'));sal=secrets.token_hex(16)
  sv('usuarios',{lg:{'nome':str(d.get('nome') or lg).strip(),'sal':sal,'hash':hs(d['senha'],sal),'admin':True,'ativo':True,'trocar':False,'criado':agora()}})
 return {'token':nova_sessao(lg),**pub(user(lg))}
@app.post('/api/login')
def login(d:dict=Body(...)):
 lg=str(d.get('usuario','')).strip().lower();u=user(lg)
 if not u or not u.get('ativo',True) or not hmac.compare_digest(hs(str(d.get('senha','')),u['sal']),u['hash']):
  time.sleep(1.5);raise HTTPException(401,'usuario ou senha incorretos')
 return {'token':nova_sessao(lg),**pub(u)}
@app.post('/api/sair')
def sair(authorization:str=Header(None)):
 with L:s=ld('sessoes');s.pop((authorization or '').replace('Bearer ',''),None);sv('sessoes',s)
 return {'ok':1}
@app.get('/api/eu')
def eu(authorization:str=Header(None)):return pub(sessao(authorization,True))
@app.post('/api/senha')
def senha(d:dict=Body(...),authorization:str=Header(None)):
 u=sessao(authorization,True)
 if not hmac.compare_digest(hs(str(d.get('atual','')),u['sal']),u['hash']):time.sleep(1);raise HTTPException(400,'senha atual incorreta')
 checa_senha(d.get('nova'))
 with L:
  us=ld('usuarios');sal=secrets.token_hex(16);us[u['login']].update(sal=sal,hash=hs(d['nova'],sal),trocar=False);sv('usuarios',us)
 return {'ok':1}
@app.get('/api/usuarios')
def usuarios(authorization:str=Header(None)):
 admin(authorization);return [pub(dict(v,login=k)) for k,v in sorted(ld('usuarios').items())]
@app.post('/api/usuarios')
def salvar_usuario(d:dict=Body(...),authorization:str=Header(None)):
 a=admin(authorization);lg=str(d.get('usuario','')).strip().lower()
 if not re.fullmatch(r'[a-z0-9._-]{2,30}',lg):raise HTTPException(400,'usuario invalido (use letras, numeros, ponto ou traco)')
 with L:
  us=ld('usuarios');novo=lg not in us;u=us.setdefault(lg,{'ativo':True,'admin':False,'criado':agora()})
  if novo and not d.get('senha'):raise HTTPException(400,'defina uma senha provisoria')
  if d.get('nome'):u['nome']=str(d['nome']).strip()
  u.setdefault('nome',lg)
  if d.get('senha'):checa_senha(d['senha']);u['sal']=secrets.token_hex(16);u['hash']=hs(d['senha'],u['sal']);u['trocar']=True
  for k in ('ativo','admin'):
   if k in d and lg!=a['login']:u[k]=bool(d[k])
  sv('usuarios',us)
 log(a,'usuario_criado' if novo else 'usuario_alterado','',usuario=lg,**{k:d[k] for k in ('nome','ativo','admin') if k in d},senha_redefinida=bool(d.get('senha')))
 return pub(dict(u,login=lg))
@app.post('/api/atualizacao/publicar')
async def publicar(versao:str,r:Request,x_chave:str=Header(None)):
 if not UPKEY or not hmac.compare_digest(x_chave or '',UPKEY):time.sleep(2);raise HTTPException(403,'chave invalida')
 if not re.fullmatch(r'v?\d+\.\d+\.\d+',versao):raise HTTPException(400,'versao invalida')
 t=A+'/novo.tmp';h=hashlib.sha256();n=0
 with open(t,'wb') as o:
  async for c in r.stream():o.write(c);h.update(c);n+=len(c)
 if n<100000:os.remove(t);raise HTTPException(400,'arquivo pequeno demais')
 os.replace(t,A+'/AscentBases.exe');info={'versao':versao.lstrip('v'),'sha256':h.hexdigest(),'tamanho':n,'publicado':agora()}
 sv('atualizacao/info',info);return info
@app.get('/api/atualizacao')
def atualizacao(authorization:str=Header(None)):
 sessao(authorization,True);return ld('atualizacao/info')
@app.get('/api/atualizacao/baixar')
def baixar_atualizacao(authorization:str=Header(None)):
 sessao(authorization,True)
 if not os.path.exists(A+'/AscentBases.exe'):raise HTTPException(404,'sem atualizacao')
 return FileResponse(A+'/AscentBases.exe',media_type='application/octet-stream')
@app.get('/api/bases')
def bases(authorization:str=Header(None)):
 sessao(authorization);s=ld('estado')
 return [dict(nome=n,**s.get(n,{})) for n in sorted(os.listdir(B))]
@app.get('/api/bases/{n}/baixar')
def baixar(n,consulta:int=0,authorization:str=Header(None)):
 u=sessao(authorization);n=nm(n);p=B+'/'+n
 if not os.path.exists(p):raise HTTPException(404,'base nao existe')
 e=ld('estado').get(n,{}) if consulta else pegar(n,u)
 log(u,'consulta' if consulta else 'retirada',n,versao=e.get('versao',0))
 def g():
  z=zlib.compressobj(6,zlib.DEFLATED,31)
  with open(p,'rb') as f:
   while c:=f.read(1<<20):yield z.compress(c)
  yield z.flush()
 return StreamingResponse(g(),media_type='application/gzip',headers={'X-Versao':str(e.get('versao',0)),'X-SHA256':e.get('sha256',''),'X-Tamanho':str(os.path.getsize(p))})
@app.post('/api/bases/{n}/retirar')
def retirar(n,authorization:str=Header(None)):
 u=sessao(authorization);n=nm(n)
 if not os.path.exists(B+'/'+n):raise HTTPException(404,'base nao existe')
 e=pegar(n,u);log(u,'retirada',n,versao=e.get('versao',0),sem_download=1);return dict(nome=n,**e)
@app.post('/api/bases/{n}/liberar')
def liberar(n,authorization:str=Header(None)):
 u=sessao(authorization);n=nm(n)
 with L:s=ld('estado');livre(s.setdefault(n,{}),u);sv('estado',s)
 log(u,'liberou_sem_alteracao',n);return {'ok':1}
@app.delete('/api/bases/{n}')
def apagar(n,authorization:str=Header(None)):
 a=admin(authorization);n=nm(n);p=B+'/'+n
 if not os.path.exists(p):raise HTTPException(404,'base nao existe')
 os.makedirs(D+'/lixeira',exist_ok=True);d=D+'/lixeira/'+n[:-4]+'__'+time.strftime('%Y%m%d-%H%M%S')+'.FDB'
 with L:s=ld('estado');e=s.pop(n,{});os.replace(p,d);sv('estado',s)
 log(a,'base_apagada',n,versao=e.get('versao',0),guardada_como=os.path.basename(d),estava_com=[c.get('tecnico') for c in e.get('com') or []])
 return {'ok':1}
@app.post('/api/envio')
def envio(authorization:str=Header(None)):
 sessao(authorization);i=uuid.uuid4().hex;open(U+'/'+i,'wb').close();return {'id':i}
@app.put('/api/envio/{i}')
async def parte(i,pos:int,r:Request,authorization:str=Header(None)):
 sessao(authorization)
 if not re.fullmatch('[0-9a-f]{32}',i):raise HTTPException(400)
 f=U+'/'+i
 if os.path.getsize(f)!=pos:raise HTTPException(409,str(os.path.getsize(f)))
 with open(f,'ab') as o:
  async for c in r.stream():o.write(c)
 return {'tamanho':os.path.getsize(f)}
@app.post('/api/envio/{i}/fim')
def fim(i,nome:str,versao:int,sha256:str,authorization:str=Header(None)):
 u=sessao(authorization);n=nm(nome)
 if not re.fullmatch('[0-9a-f]{32}',i):raise HTTPException(400)
 gz=U+'/'+i;raw=gz+'.fdb';h=hashlib.sha256()
 with gzip.open(gz,'rb') as a,open(raw,'wb') as b:
  while c:=a.read(1<<20):h.update(c);b.write(c)
 os.remove(gz)
 if h.hexdigest()!=sha256.lower():
  os.remove(raw);log(u,'erro_integridade',n);raise HTTPException(422,'arquivo chegou corrompido, envie de novo')
 ts=time.strftime('%Y%m%d-%H%M%S')
 with L:
  s=ld('estado');e=s.setdefault(n,{});cur=e.get('versao',0)
  if versao!=cur:
   d=C+'/'+n[:-4]+'__'+u['login']+'_'+ts+'.FDB';os.replace(raw,d)
   log(u,'conflito',n,sua_versao=versao,versao_vps=cur,salva_como=os.path.basename(d))
   raise HTTPException(409,'a base foi alterada na VPS por '+str(e.get('por'))+' depois que voce pegou. Sua versao foi guardada separada.')
  p=B+'/'+n
  if os.path.exists(p):
   vd=V+'/'+n[:-4];os.makedirs(vd,exist_ok=True);os.replace(p,vd+'/'+ts+'_v'+str(cur)+'.FDB')
   for o in sorted(os.listdir(vd))[:-KEEP]:os.remove(vd+'/'+o)
  os.replace(raw,p)
  e.update(versao=cur+1,sha256=sha256.lower(),tamanho=os.path.getsize(p),atualizado=agora(),por=u['nome']);livre(e,u);sv('estado',s)
 log(u,'devolucao' if cur else 'base_nova',n,versao=cur+1,tamanho=e['tamanho'])
 return dict(nome=n,**e)
@app.get('/api/log')
def lg(limite:int=300,base:str=None,authorization:str=Header(None)):
 sessao(authorization)
 try:ls=open(D+'/log.jsonl',encoding='utf-8').readlines()
 except FileNotFoundError:ls=[]
 r=[json.loads(x) for x in reversed(ls)]
 if base:r=[x for x in r if x['base']==base]
 return r[:limite]
