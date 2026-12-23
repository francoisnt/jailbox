configure_downloader_proxy() {
    core_tool resource downloader "$SSH_CONFIG" "$CONTAINER_NAME" "${NETWORK_STATE[proxy_url]}"
}
