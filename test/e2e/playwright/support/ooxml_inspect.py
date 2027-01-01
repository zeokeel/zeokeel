#!/usr/bin/env python3
"""把 .xlsx / .docx / .pptx 的可见结构输出为 JSON（只用标准库），供真实模型评测核对产物。

校验产物本身（不是助理的自述）：表格单元格、段落文本与脚本属性、幻灯片背景/形状/表格。
"""
import json
import sys
import xml.etree.ElementTree as ET
import zipfile

W = '{http://schemas.openxmlformats.org/wordprocessingml/2006/main}'
P = '{http://schemas.openxmlformats.org/presentationml/2006/main}'
A = '{http://schemas.openxmlformats.org/drawingml/2006/main}'
S = '{http://schemas.openxmlformats.org/spreadsheetml/2006/main}'
R = '{http://schemas.openxmlformats.org/officeDocument/2006/relationships}'


def xlsx(path):
    z = zipfile.ZipFile(path)
    wb = ET.fromstring(z.read('xl/workbook.xml'))
    rels = ET.fromstring(z.read('xl/_rels/workbook.xml.rels'))
    relmap = {r.get('Id'): r.get('Target') for r in rels}
    shared = []
    if 'xl/sharedStrings.xml' in z.namelist():
        ss = ET.fromstring(z.read('xl/sharedStrings.xml'))
        for si in ss.findall(S + 'si'):
            shared.append(''.join(t.text or '' for t in si.iter(S + 't')))
    sheets = []
    for sh in wb.find(S + 'sheets'):
        name = sh.get('name')
        rid = sh.get(R + 'id')
        target = relmap[rid]
        if target.startswith('/'):
            target = target.lstrip('/')
        elif not target.startswith('xl/'):
            target = 'xl/' + target
        root = ET.fromstring(z.read(target))
        cells = {}
        for c in root.iter(S + 'c'):
            ref = c.get('r')
            t = c.get('t')
            v = c.find(S + 'v')
            f = c.find(S + 'f')
            is_ = c.find(S + 'is')
            val = None
            if t == 's' and v is not None:
                val = shared[int(v.text)]
            elif t == 'inlineStr' and is_ is not None:
                val = ''.join(x.text or '' for x in is_.iter(S + 't'))
            elif v is not None:
                val = v.text
            elif t == 'str' and v is not None:
                val = v.text
            if val is not None or f is not None:
                cells[ref] = {'v': val, 'f': f.text if f is not None else None}
        sheets.append({'name': name, 'cells': cells})
    return {'kind': 'xlsx', 'sheets': sheets}


def docx(path):
    z = zipfile.ZipFile(path)
    root = ET.fromstring(z.read('word/document.xml'))
    body = root.find(W + 'body')
    paragraphs = []
    tables = []

    def para(el):
        runs = []
        for r in el.iter(W + 'r'):
            txt = ''.join(t.text or '' for t in r.iter(W + 't'))
            va = r.find(W + 'rPr/' + W + 'vertAlign')
            sz = r.find(W + 'rPr/' + W + 'sz')
            runs.append({
                'text': txt,
                'vertAlign': va.get(W + 'val') if va is not None else None,
                'sz': sz.get(W + 'val') if sz is not None else None,
            })
        return {'text': ''.join(r['text'] for r in runs), 'runs': runs}

    def walk(el):
        for child in el:
            tag = child.tag.split('}')[-1]
            if tag == 'p':
                paragraphs.append(para(child))
            elif tag == 'tbl':
                rows = []
                for tr in child.findall(W + 'tr'):
                    cells = []
                    for tc in tr.findall(W + 'tc'):
                        cells.append(''.join(t.text or '' for t in tc.iter(W + 't')))
                    rows.append(cells)
                tables.append({'rows': rows})

    walk(body)
    return {'kind': 'docx', 'paragraphs': paragraphs, 'tables': tables}


def pptx(path):
    z = zipfile.ZipFile(path)
    pres = ET.fromstring(z.read('ppt/presentation.xml'))
    sz = pres.find(P + 'sldSz')
    slide_size = {'cx': int(sz.get('cx')), 'cy': int(sz.get('cy'))} if sz is not None else None
    rels = ET.fromstring(z.read('ppt/_rels/presentation.xml.rels'))
    relmap = {r.get('Id'): r.get('Target') for r in rels}
    slides = []
    for i, sp in enumerate(pres.find(P + 'sldIdLst'), 1):
        rid = sp.get(R + 'id')
        target = relmap[rid]
        if not target.startswith('ppt/'):
            target = 'ppt/' + target.lstrip('/')
        root = ET.fromstring(z.read(target))
        bg = None
        bg_el = root.find('.//' + P + 'bg')
        if bg_el is not None:
            clr = bg_el.find('.//' + A + 'srgbClr')
            scheme = bg_el.find('.//' + A + 'schemeClr')
            if clr is not None:
                bg = clr.get('val')
            elif scheme is not None:
                bg = 'scheme:' + (scheme.get('val') or '')
        shapes, tables, pics = [], [], []
        for el in root.iter():
            tag = el.tag.split('}')[-1]
            if tag == 'sp':
                name_el = el.find('.//' + P + 'cNvPr')
                tx = el.find('.//' + A + 't')
                xfrm = el.find('.//' + A + 'xfrm')
                off = xfrm.find(A + 'off') if xfrm is not None else None
                ext = xfrm.find(A + 'ext') if xfrm is not None else None
                shapes.append({
                    'name': name_el.get('name') if name_el is not None else '',
                    'text': tx.text if tx is not None else '',
                    'x': int(off.get('x')) if off is not None else None,
                    'y': int(off.get('y')) if off is not None else None,
                    'cx': int(ext.get('cx')) if ext is not None else None,
                    'cy': int(ext.get('cy')) if ext is not None else None,
                })
            elif tag == 'pic':
                name_el = el.find('.//' + P + 'cNvPr')
                xfrm = el.find('.//' + A + 'xfrm')
                off = xfrm.find(A + 'off') if xfrm is not None else None
                ext = xfrm.find(A + 'ext') if xfrm is not None else None
                pics.append({
                    'name': name_el.get('name') if name_el is not None else '',
                    'x': int(off.get('x')) if off is not None else None,
                    'y': int(off.get('y')) if off is not None else None,
                    'cx': int(ext.get('cx')) if ext is not None else None,
                    'cy': int(ext.get('cy')) if ext is not None else None,
                })
            elif tag == 'graphicFrame':
                name_el = el.find('.//' + P + 'cNvPr')
                tbl = el.find('.//' + A + 'tbl')
                if tbl is not None:
                    rows = []
                    for tr in tbl.findall(A + 'tr'):
                        rows.append([''.join(t.text or '' for t in tc.iter(A + 't')) for tc in tr.findall(A + 'tc')])
                    tables.append({'name': name_el.get('name') if name_el is not None else '', 'rows': rows})
        slides.append({'index': i, 'bg': bg, 'shapes': shapes, 'tables': tables, 'pics': pics})
    return {'kind': 'pptx', 'slideSize': slide_size, 'slides': slides}


def main():
    path = sys.argv[1]
    if path.endswith('.xlsx') or path.endswith('.xlsm'):
        out = xlsx(path)
    elif path.endswith('.docx'):
        out = docx(path)
    elif path.endswith('.pptx'):
        out = pptx(path)
    else:
        raise SystemExit('unsupported file: ' + path)
    json.dump(out, sys.stdout, ensure_ascii=False)


if __name__ == '__main__':
    main()
