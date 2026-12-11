-- Triptych-Triumvirate release database
-- Generated: 2026-12-01 (sanitized snapshot of live peq, custom DB version 536)
-- Removed: accounts, characters, guilds, inventory, banks, mercs, houses, mail, petitions,
--          trader/buyer, discovery, data/spell buckets, all player+qs event logs, spire telemetry,
--          discord webhooks, login API/admin tokens, keyring, GM IPs, and other secrets.
--          All player- and guild-identifying rows are truncated and ownership columns cleared.
-- Kept: items, npcs, spawns, merchants, loot, spells, AA ranks, factions, zones, quest globals (world).
-- Import: mysql -u root < release-peq.sql   (creates database 
`
release_peq
`
)
-- Triptych-Triumvirate release database
-- Generated: 2026-12-01 (sanitized snapshot of live peq, custom DB version 536)
-- Removed: accounts, characters, guilds, inventory, banks, mercs, houses, mail, petitions,
--          trader/buyer, discovery, data/spell buckets, all player+qs event logs, spire telemetry,
--          discord webhooks, login API/admin tokens, keyring, GM IPs, and other secrets.
--          All player- and guild-identifying rows are truncated and ownership columns cleared.
-- Kept: items, npcs, spawns, merchants, loot, spells, AA ranks, factions, zones, quest globals (world).
-- Import: mysql -u root < release-peq.sql   (creates database 
`
release_peq
`
)
/*M!999999\- enable the sandbox mode */ 
-- MariaDB dump 10.19-12.3.2-MariaDB, for Win64 (AMD64)
--
-- Host: localhost    Database: release_peq
-- ------------------------------------------------------
-- Server version	12.3.2-MariaDB

/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */;
/*!40101 SET @OLD_CHARACTER_SET_RESULTS=@@CHARACTER_SET_RESULTS */;
/*!40101 SET @OLD_COLLATION_CONNECTION=@@COLLATION_CONNECTION */;
/*!40101 SET NAMES utf8mb4 */;
/*!40103 SET @OLD_TIME_ZONE=@@TIME_ZONE */;
/*!40103 SET TIME_ZONE='+00:00' */;
/*!40014 SET @OLD_UNIQUE_CHECKS=@@UNIQUE_CHECKS, UNIQUE_CHECKS=0 */;
/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;
/*!40101 SET @OLD_SQL_MODE=@@SQL_MODE, SQL_MODE='NO_AUTO_VALUE_ON_ZERO' */;
/*M!100616 SET @OLD_NOTE_VERBOSITY=@@NOTE_VERBOSITY, NOTE_VERBOSITY=0 */;

--
-- Current Database: `release_peq`
--

CREATE DATABASE /*!32312 IF NOT EXISTS*/ `release_peq` /*!40100 DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_uca1400_ai_ci */;

USE `release_peq`;

--
-- Table structure for table `aa_ability`
--

DROP TABLE IF EXISTS `aa_ability`;
/*!40101 SET @saved_cs_client     = @@character_set_client */;
/*!40101 SET character_set_client = utf8mb4 */;
CREATE TABLE `aa_ability` (
  `id` int(10) unsigned NOT NULL,
  `name` text NOT NULL,
