#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""Verify a frontend's local JS/CSS responses (Python 2.7 and Python 3)."""
from __future__ import print_function
import sys
import re
import os
from multiprocessing.dummy import Pool
try:
    from html.parser import HTMLParser
    from urllib.request import Request, urlopen
    from urllib.parse import urljoin, urlsplit
except ImportError:
    from HTMLParser import HTMLParser
    from urllib2 import Request, urlopen
    from urlparse import urljoin, urlsplit


class Assets(HTMLParser):
    def __init__(self):
        HTMLParser.__init__(self)
        self.items = set()

    def handle_starttag(self, tag, attrs):
        values = dict(attrs)
        value = values.get('src') if tag == 'script' else values.get('href') if tag == 'link' else None
        if value and re.search(r'\.(js|css)(\?|$)', value):
            self.items.add(value)


def verify(base):
    parsed = urlsplit(base)
    if parsed.scheme not in ['http', 'https'] or not parsed.hostname or parsed.username or parsed.password:
        raise ValueError('Supply an HTTP(S) frontend URL without credentials')
    response = urlopen(Request(base, headers={'Cache-Control': 'no-cache'}), timeout=10)
    try:
        if urlsplit(response.geturl()).netloc != parsed.netloc:
            raise ValueError('Frontend redirects outside its expected origin')
        page = response.read(2097152)
        if response.getcode() != 200 or b'<html' not in page.lower():
            raise ValueError('Frontend entry is not a successful HTML page')
    finally:
        response.close()
    parser = Assets()
    parser.feed(page.decode('utf-8', 'replace'))
    urls = sorted(set(urljoin(base, value) for value in parser.items
                      if urlsplit(urljoin(base, value)).netloc == parsed.netloc))
    if len(urls) > 1000:
        raise ValueError('Unexpectedly large frontend asset list')

    def check(url):
        path = urlsplit(url).path
        try:
            request = Request(url, headers={'Cache-Control': 'no-cache', 'Range': 'bytes=0-255'})
            result = urlopen(request, timeout=10)
            try:
                mime = result.headers.get('Content-Type', '').lower()
                body = result.read(256)
                expected = 'javascript' if path.endswith('.js') else 'text/css'
                valid = (result.getcode() in [200, 206] and expected in mime
                         and not re.search(br'<(?:!doctype|html)', body, re.I)
                         and urlsplit(result.geturl()).netloc == parsed.netloc)
                return None if valid else '%s: HTTP %s, type %s' % (path, result.getcode(), mime)
            finally:
                result.close()
        except Exception as error:
            return '%s: %s' % (path, type(error).__name__)

    pool = Pool(4)
    try:
        failures = [item for item in pool.map(check, urls) if item]
    finally:
        pool.close()
        pool.join()
    if failures:
        for failure in failures[:20]:
            print('Invalid frontend asset: ' + failure, file=sys.stderr)
        raise ValueError('%s of %s local frontend assets failed' % (len(failures), len(urls)))
    print('Frontend HTML and %s local JS/CSS assets verified' % len(urls))


if __name__ == '__main__':
    try:
        if len(sys.argv) == 4 and sys.argv[1] == '--node-port':
            port = int(sys.argv[2])
            if port < 1 or port > 65535:
                raise ValueError('Invalid frontend NodePort')
            host = os.environ.get('K3SOPS_FRONTEND_CHECK_HOST') or urlsplit(sys.argv[3]).hostname
            if not host or re.search(r'[/@?#\s]', host):
                raise ValueError('Invalid frontend node address')
            if ':' in host and not host.startswith('['):
                host = '[' + host + ']'
            target = 'http://%s:%s/' % (host, port)
        elif len(sys.argv) == 2:
            target = sys.argv[1]
        else:
            raise ValueError('Usage: verify-frontend-assets.py HTTP_FRONTEND_URL')
        verify(target)
    except Exception as error:
        print('Frontend validation failed: ' + str(error), file=sys.stderr)
        sys.exit(1)
