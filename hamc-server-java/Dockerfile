#################
# 1 Build Image #
#################

ARG BUILD_FROM
ARG BUILD_VERSION

# Web UI (file manager, console, whitelist, stats, MQTT): small static Go binary
FROM golang:1.23-alpine AS ui-build
WORKDIR /src
COPY ui/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /hamc-ui .

FROM ${BUILD_FROM}

##################
# 2 Modify Image #
##################

# Set S6 wait time
ENV S6_CMD_WAIT_FOR_SERVICES=1 \
    S6_CMD_WAIT_FOR_SERVICES_MAXTIME=0 \
    S6_SERVICES_GRACETIME=0

##################
# 3 Install apps #
##################

# Add rootfs
COPY rootfs/ /

# Uses /bin for compatibility purposes
# hadolint ignore=DL4005
RUN if [ ! -f /bin/sh ] && [ -f /usr/bin/sh ]; then ln -s /usr/bin/sh /bin/sh; fi && \
    if [ ! -f /bin/bash ] && [ -f /usr/bin/bash ]; then ln -s /usr/bin/bash /bin/bash; fi

# Modules
ARG MODULES="00-banner.sh 00-global_var.sh"

# Automatic modules download
ADD "https://raw.githubusercontent.com/alexbelgium/hassio-addons/master/.templates/ha_automodules.sh" "/ha_automodules.sh"
RUN chmod 744 /ha_automodules.sh && /ha_automodules.sh "$MODULES" && rm /ha_automodules.sh

# Manual apps
ENV PACKAGES=""

# Automatic apps & bashio
ADD "https://raw.githubusercontent.com/alexbelgium/hassio-addons/master/.templates/ha_autoapps.sh" "/ha_autoapps.sh"
RUN chmod 744 /ha_autoapps.sh && /ha_autoapps.sh "$PACKAGES" && rm /ha_autoapps.sh

# Optional playit.gg tunnel agent (for connections without port forwarding / behind CGNAT)
# Pinned on purpose: bump PLAYIT_VERSION when playit deprecates the old agent version.
# The release asset names (playit-linux-amd64 / playit-linux-aarch64) match BUILD_ARCH.
ARG BUILD_ARCH=amd64
ARG PLAYIT_VERSION=v1.2.0
ADD "https://github.com/playit-cloud/playit-agent/releases/download/${PLAYIT_VERSION}/playit-linux-${BUILD_ARCH}" "/usr/local/bin/playit"
RUN chmod 755 /usr/local/bin/playit

# Web UI (ingress panel) and the server supervisor (lets the UI start the server again)
COPY --from=ui-build /hamc-ui /usr/local/bin/hamc-ui
RUN chmod 755 /usr/local/bin/hamc-supervise /usr/local/bin/hamc-servers /usr/local/bin/hamc-wait

################
# 4 Entrypoint #
################

# Add entrypoint
ENV S6_STAGE2_HOOK=/ha_entrypoint.sh
ADD "https://raw.githubusercontent.com/alexbelgium/hassio-addons/master/.templates/ha_entrypoint.sh" "/ha_entrypoint.sh"

# Entrypoint modifications
ADD "https://raw.githubusercontent.com/alexbelgium/hassio-addons/master/.templates/ha_entrypoint_modif.sh" "/ha_entrypoint_modif.sh"
RUN chmod 777 /ha_entrypoint.sh /ha_entrypoint_modif.sh && /ha_entrypoint_modif.sh && rm /ha_entrypoint_modif.sh

# Let the stop handler wait until Minecraft has saved. The build fails on purpose if the downloaded
# entrypoint no longer has the expected line, because stopping the add-on would then lose progress.
RUN sed -i 's#^  wait || true$#  /usr/local/bin/hamc-wait || true#' /ha_entrypoint.sh && \
    [ "$(grep -c '^  /usr/local/bin/hamc-wait || true$' /ha_entrypoint.sh)" = 1 ] && bash -n /ha_entrypoint.sh

ENTRYPOINT [ "/usr/bin/env" ]
CMD [ "/ha_entrypoint.sh" ]

############
# 5 Labels #
############

ARG BUILD_ARCH
ARG BUILD_DATE
ARG BUILD_DESCRIPTION
ARG BUILD_NAME
ARG BUILD_REF
ARG BUILD_REPOSITORY
ARG BUILD_VERSION
LABEL \
    io.hass.name="${BUILD_NAME}" \
    io.hass.description="${BUILD_DESCRIPTION}" \
    io.hass.arch="${BUILD_ARCH}" \
    io.hass.type="addon" \
    io.hass.version=${BUILD_VERSION} \
    maintainer="kingjeykey (https://github.com/kingjeykey)" \
    org.opencontainers.image.title="${BUILD_NAME}" \
    org.opencontainers.image.description="${BUILD_DESCRIPTION}" \
    org.opencontainers.image.vendor="Home Assistant Add-ons" \
    org.opencontainers.image.authors="kingjeykey (https://github.com/kingjeykey)" \
    org.opencontainers.image.licenses="MIT" \
    org.opencontainers.image.url="https://github.com/kingjeykey/HAMC-Minecraft-HAOS" \
    org.opencontainers.image.source="https://github.com/${BUILD_REPOSITORY}" \
    org.opencontainers.image.documentation="https://github.com/${BUILD_REPOSITORY}/blob/main/README.md" \
    org.opencontainers.image.created=${BUILD_DATE} \
    org.opencontainers.image.revision=${BUILD_REF} \
    org.opencontainers.image.version=${BUILD_VERSION}
