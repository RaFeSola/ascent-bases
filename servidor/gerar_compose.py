"""Gera o docker-compose.yml do servidor com o main.py embutido (comprimido).

Uso: python servidor/gerar_compose.py > docker-compose.yml
O Docker Manager da Hostinger aceita no máximo 8192 caracteres, por isso o código vai comprimido.
"""
import base64, os, zlib

aqui = os.path.dirname(os.path.abspath(__file__))
codigo = open(os.path.join(aqui, "main.py"), encoding="utf-8").read()
b64 = base64.b64encode(zlib.compress(codigo.encode(), 9)).decode()
linha = "import zlib,base64\n      exec(zlib.decompress(base64.b64decode('" + b64 + "')))"
modelo = open(os.path.join(aqui, "docker-compose.modelo.yml"), encoding="utf-8").read()
saida = modelo.replace("#CODIGO#", linha)
assert len(saida) < 8192, f"compose grande demais: {len(saida)}"
print(saida, end="")
