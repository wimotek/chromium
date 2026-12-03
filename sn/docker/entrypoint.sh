#!/bin/sh
set -eu

DATA_DIR="${SN_DATA_DIR:-/data}"
CERTS_DIR="${SN_CERTS_DIR:-/certs}"
FALLBACK_CERT_DIR="${DATA_DIR}/certs"

mkdir -p "${DATA_DIR}/backups" "${FALLBACK_CERT_DIR}"

resolve_cert_pair() {
  for pair in \
    "${CERTS_DIR}/fullchain.pem:${CERTS_DIR}/privkey.pem" \
    "${CERTS_DIR}/fullchain.pem:${CERTS_DIR}/prikey.pem" \
    "${CERTS_DIR}/fullchain:${CERTS_DIR}/prikey" \
    "${CERTS_DIR}/tls.crt:${CERTS_DIR}/tls.key" \
    "${CERTS_DIR}/server.crt:${CERTS_DIR}/server.key"
  do
    cert_file="${pair%%:*}"
    key_file="${pair##*:}"
    if [ -r "${cert_file}" ] && [ -s "${cert_file}" ] && [ -r "${key_file}" ] && [ -s "${key_file}" ]; then
      echo "${cert_file}:${key_file}"
      return 0
    fi
  done
  return 1
}

if resolved="$(resolve_cert_pair)"; then
  export SN_TLS_CERT="${resolved%%:*}"
  export SN_TLS_KEY="${resolved##*:}"
  echo "[sn] Loaded mounted TLS certificate from ${SN_TLS_CERT}"
else
  SELF_CERT="${FALLBACK_CERT_DIR}/selfsigned.crt"
  SELF_KEY="${FALLBACK_CERT_DIR}/selfsigned.key"
  if [ ! -s "${SELF_CERT}" ] || [ ! -s "${SELF_KEY}" ]; then
    echo "[sn] /certs is empty or unmounted; generating non-root self-signed TLS certificate in ${FALLBACK_CERT_DIR}"
    openssl req -x509 -newkey rsa:2048 -sha256 -days 825 -nodes \
      -keyout "${SELF_KEY}" \
      -out "${SELF_CERT}" \
      -subj "/CN=${SN_TLS_CN:-sn.local}/O=SN Anti-Counterfeit" \
      -addext "subjectAltName=DNS:localhost,DNS:sn.local,IP:127.0.0.1" >/dev/null 2>&1
    chmod 600 "${SELF_KEY}"
    chmod 644 "${SELF_CERT}"
  fi
  export SN_TLS_CERT="${SELF_CERT}"
  export SN_TLS_KEY="${SELF_KEY}"
fi

exec "$@"
