# Local-only strategy service. Not published. The pod runs as uid 10001
# and the broker dials :50055. CI passes the wheel built in the same run.
# The digest is the manifest list for python:3.12-slim-bookworm.
FROM python:3.12-slim-bookworm@sha256:632b142d1919e68b62ff253ce73cec78dc0ea7ae7809f096f50e36311ac3d0b2

RUN groupadd --gid 10001 foreverbull \
 && useradd --uid 10001 --gid 10001 --create-home --home-dir /home/foreverbull --shell /usr/sbin/nologin foreverbull

ARG FB_WHEEL=dist/foreverbull-0.0.0-py3-none-any.whl
# pip rejects a wheel whose filename is not the package, version, and tags.
COPY ${FB_WHEEL} /tmp/foreverbull-0.0.0-py3-none-any.whl
RUN python -m venv /opt/foreverbull \
 && /opt/foreverbull/bin/pip install --no-cache-dir /tmp/foreverbull-0.0.0-py3-none-any.whl \
 && rm /tmp/foreverbull-0.0.0-py3-none-any.whl

COPY service/algorithm.py /app/algorithm.py

USER foreverbull
WORKDIR /app
ENV PATH=/opt/foreverbull/bin:$PATH \
    FOREVERBULL_ALGORITHM=/app/algorithm.py \
    PYTHONUNBUFFERED=1
EXPOSE 50055
CMD ["python", "-m", "foreverbull.service_server"]
