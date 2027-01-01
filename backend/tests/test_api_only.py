"""The team service must not host desktop assets, even after a local UI build."""
from fastapi.testclient import TestClient

from app.main import app


def test_no_web_pages_or_asset_mount():
    assert not any(getattr(route, 'path', '') == '/assets' for route in app.routes)
    with TestClient(app) as client:
        for path in ('/', '/index.html', '/entries', '/favicon.png', '/favicon.ico',
                     '/assets/index.js', '/docs', '/redoc'):
            response = client.get(path, headers={'Accept': 'text/html'})
            assert response.status_code == 404, path
            assert response.headers['content-type'].startswith('application/json'), path


def test_team_api_without_web_pages():
    with TestClient(app) as client:
        assert client.get('/api/health').json()['status'] == 'ok'
        assert client.get('/api/bootstrap').status_code == 200
        assert client.get('/api/entries').status_code == 401
        for path in ('/api', '/api/does-not-exist'):
            response = client.get(path)
            assert response.status_code == 404
            assert response.json()['detail'] == '接口不存在'
